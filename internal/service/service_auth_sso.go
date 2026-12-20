// service_auth_sso.go —— 企业级 OIDC / GitLab / GitHub OAuth2 SSO 状态机与 PKCE 编排。
// IdP 协议交互与 JIT 建号见同包 service_auth_sso_idp.go。
package service

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	argus "github.com/yi-nology/argus/biz/model/argus"
	"github.com/yi-nology/argus/internal/config"
	"github.com/yi-nology/argus/internal/oidc"
	"github.com/yi-nology/argus/internal/outbound"
	"github.com/yi-nology/argus/internal/storage"
)

const (
	ssoStateTTL     = 10 * time.Minute
	ssoExchangeTTL  = 60 * time.Second
	ssoHTTPTimeout  = 10 * time.Second
	ssoMaxRespBytes = 1 << 20
)

// ssoPendingState 授权跳转待完成上下文（存 DB，跨副本共享）。
type ssoPendingState struct {
	Verifier string `json:"verifier"`
	Nonce    string `json:"nonce"`
	Redirect string `json:"redirect"`
}

// ssoExchangeTicket 一次性 sso_code 换票票据（存 DB，跨副本共享）。
type ssoExchangeTicket struct {
	Token     string `json:"token"`
	Username  string `json:"username"`
	Role      string `json:"role"`
	Scope     string `json:"scope"`
	ExpiresAt int64  `json:"expires_at"`
}

type ssoEndpoints struct {
	authURL     string
	tokenURL    string
	userInfoURL string
}

type ssoManager struct {
	mu      sync.Mutex
	httpCli *http.Client
	oidcFP  string
	oidcCli *oidc.Client
}

// standardOIDCEnabled 判断 oidc provider 是否走标准 OIDC 协议（issuer 驱动 Discovery）。
func standardOIDCEnabled(cfg config.SSOConfig) bool {
	return strings.EqualFold(strings.TrimSpace(cfg.Provider), "oidc") &&
		strings.TrimSpace(cfg.IssuerURL) != ""
}

// standardOIDC 返回标准 OIDC 客户端（按配置指纹缓存，配置变更时重建）。
func (m *ssoManager) standardOIDC(cfg config.SSOConfig) (*oidc.Client, error) {
	fp := strings.Join([]string{
		cfg.IssuerURL, cfg.ClientID, cfg.ClientSecret, cfg.RedirectURL,
		cfg.EffectiveScopes(), cfg.AuthURL, cfg.TokenURL, cfg.UserInfoURL,
	}, "\x00")
	m.mu.Lock()
	if m.oidcCli != nil && m.oidcFP == fp {
		cli := m.oidcCli
		m.mu.Unlock()
		return cli, nil
	}
	m.mu.Unlock()
	cli, err := oidc.New(oidc.Config{
		IssuerURL:    cfg.IssuerURL,
		ClientID:     cfg.ClientID,
		ClientSecret: cfg.ClientSecret,
		RedirectURL:  cfg.RedirectURL,
		Scopes:       cfg.EffectiveScopes(),
		HTTPClient:   outbound.TrustedClient(&http.Client{Timeout: ssoHTTPTimeout}),
		AuthURL:      cfg.AuthURL,
		TokenURL:     cfg.TokenURL,
		UserInfoURL:  cfg.UserInfoURL,
	})
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	m.oidcCli = cli
	m.oidcFP = fp
	m.mu.Unlock()
	return cli, nil
}

func newSSOManager() *ssoManager {
	return &ssoManager{httpCli: &http.Client{Timeout: ssoHTTPTimeout}}
}

func ssoManagerOf(s *Service) *ssoManager {
	s.ssoMu.Lock()
	defer s.ssoMu.Unlock()
	if s.sso == nil {
		s.sso = newSSOManager()
	}
	return s.sso
}

func randomURLSafe(nBytes int) (string, error) {
	b := make([]byte, nBytes)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func pkceS256Challenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func safeSSORedirectPath(raw string) string {
	raw = strings.TrimSpace(raw)
	if strings.HasPrefix(raw, "/") && !strings.HasPrefix(raw, "//") && !strings.HasPrefix(raw, "/login") {
		return raw
	}
	return "/dashboard"
}

// discardSSOState 作废未完成登录的 state（OP 回跳 error 路径，防状态残留/重放）。
func discardSSOState(ctx context.Context, s *Service, state string) {
	if s == nil || s.Store == nil || strings.TrimSpace(state) == "" {
		return
	}
	_, _, _ = s.Store.Auths().ConsumeSSOEphemeral(ctx, storage.SSOKindState, state)
}

// ssoCallbackErrorMessage 构造回调错误提示（截断防超长文本反射到跳转 URL）。
func ssoCallbackErrorMessage(code, desc string) string {
	msg := "SSO 授权失败: " + strings.TrimSpace(code)
	if d := strings.TrimSpace(desc); d != "" {
		msg += " (" + d + ")"
	}
	if r := []rune(msg); len(r) > 240 {
		msg = string(r[:240])
	}
	return msg
}

func ssoPublicConfig(s *Service) map[string]any {
	if s.Cfg == nil || !s.Cfg.SSO.Enabled() {
		return map[string]any{"enabled": false}
	}
	return map[string]any{
		"enabled":      true,
		"provider":     s.Cfg.SSO.Provider,
		"display_name": s.Cfg.SSO.EffectiveDisplayName(),
	}
}

func startSSOLogin(s *Service, ctx context.Context, redirectPath string) (string, error) {
	if s.Cfg == nil || !s.Cfg.SSO.Enabled() || s.Store == nil {
		return "", errors.New("企业 SSO 或存储未就绪")
	}
	state, err := randomURLSafe(32)
	if err != nil {
		return "", err
	}
	verifier, err := randomURLSafe(32)
	if err != nil {
		return "", err
	}
	mgr := ssoManagerOf(s)
	pending := ssoPendingState{
		Verifier: verifier,
		Redirect: safeSSORedirectPath(redirectPath),
	}
	var target string
	if standardOIDCEnabled(s.Cfg.SSO) {
		nonce, err := randomURLSafe(32)
		if err != nil {
			return "", err
		}
		cli, err := mgr.standardOIDC(s.Cfg.SSO)
		if err != nil {
			return "", err
		}
		target, err = cli.AuthorizeURL(ctx, oidc.AuthRequest{State: state, Nonce: nonce, CodeVerifier: verifier})
		if err != nil {
			return "", err
		}
		pending.Nonce = nonce
	} else {
		ep, err := resolveSSOEndpoints(s.Cfg.SSO)
		if err != nil {
			return "", err
		}
		target, err = buildLegacyAuthorizeURL(ep.authURL, s.Cfg.SSO, state, verifier)
		if err != nil {
			return "", err
		}
	}
	raw, err := json.Marshal(pending)
	if err != nil {
		return "", err
	}
	if err := s.Store.Auths().PutSSOEphemeral(ctx, storage.SSOKindState, state, string(raw), ssoStateTTL); err != nil {
		return "", fmt.Errorf("保存 SSO state 失败: %w", err)
	}
	return target, nil
}

// buildLegacyAuthorizeURL 生成 GitLab/GitHub OAuth2（或显式端点覆盖）授权地址。
func buildLegacyAuthorizeURL(authURL string, cfg config.SSOConfig, state, verifier string) (string, error) {
	u, err := url.Parse(authURL)
	if err != nil {
		return "", err
	}
	q := u.Query()
	q.Set("response_type", "code")
	q.Set("client_id", cfg.ClientID)
	q.Set("redirect_uri", cfg.RedirectURL)
	q.Set("scope", cfg.EffectiveScopes())
	q.Set("state", state)
	q.Set("code_challenge", pkceS256Challenge(verifier))
	q.Set("code_challenge_method", "S256")
	u.RawQuery = q.Encode()
	return u.String(), nil
}

func completeSSOCallback(s *Service, ctx context.Context, code, state string) (ssoCode string, redirect string, err error) {
	if s.Cfg == nil || !s.Cfg.SSO.Enabled() || s.Store == nil {
		return "", "", errors.New("企业 SSO 或存储未就绪")
	}
	mgr := ssoManagerOf(s)
	rawPending, ok, err := s.Store.Auths().ConsumeSSOEphemeral(ctx, storage.SSOKindState, state)
	if err != nil {
		return "", "", fmt.Errorf("读取 SSO state 失败: %w", err)
	}
	if !ok {
		return "", "", errors.New("SSO state 无效或已过期，请重新发起登录")
	}
	var pending ssoPendingState
	if err := json.Unmarshal([]byte(rawPending), &pending); err != nil {
		return "", "", errors.New("SSO state 载荷损坏，请重新发起登录")
	}
	var ident ssoUserIdentity
	if standardOIDCEnabled(s.Cfg.SSO) {
		cli, cerr := mgr.standardOIDC(s.Cfg.SSO)
		if cerr != nil {
			return "", "", cerr
		}
		tok, oid, cerr := cli.ExchangeIdentity(ctx, oidc.ExchangeRequest{
			Code: code, CodeVerifier: pending.Verifier, Nonce: pending.Nonce,
		})
		if cerr != nil {
			return "", "", cerr
		}
		issuer := tok.Claims.Issuer
		if issuer == "" {
			issuer = s.Cfg.SSO.IssuerURL
		}
		ident = ssoUserIdentity{username: oid.Username, email: oid.Email, issuer: issuer, subject: tok.Claims.Subject}
	} else {
		ep, cerr := resolveSSOEndpoints(s.Cfg.SSO)
		if cerr != nil {
			return "", "", cerr
		}
		accessTok, cerr := exchangeOAuthToken(ctx, mgr.httpCli, ep.tokenURL, s.Cfg.SSO, code, pending.Verifier)
		if cerr != nil {
			return "", "", cerr
		}
		ident, cerr = fetchSSOIdentity(ctx, mgr.httpCli, ep.userInfoURL, accessTok)
		if cerr != nil {
			return "", "", cerr
		}
	}
	if !ssoEmailDomainAllowed(ident.email, s.Cfg.SSO.AllowedDomains) {
		s.audit(ctx, "auth.sso_denied", "username", ident.username, "reason", "email_domain_denied")
		return "", "", errors.New("当前账号邮箱域名不在企业允许清单内")
	}
	u, err := findOrProvisionSSOUser(ctx, s.Store, ident, s.Cfg.SSO.EffectiveDefaultRole())
	if err != nil {
		return "", "", err
	}
	if u.Disabled {
		return "", "", errors.New("该账号已被管理员停用")
	}
	tok, sess, err := s.Store.Auths().CreateSession(ctx, u.ID, u.Role, sessionTTL)
	if err != nil {
		return "", "", fmt.Errorf("创建会话失败: %w", err)
	}
	s.audit(ctx, "auth.sso_login", "username", u.Username, "role", u.Role, "provider", s.Cfg.SSO.Provider)

	exchCode, err := randomURLSafe(24)
	if err != nil {
		return "", "", err
	}
	ticket := ssoExchangeTicket{
		Token: tok, Username: u.Username, Role: u.Role,
		Scope: storage.RoleToScope(u.Role), ExpiresAt: sess.ExpiresAt.Unix(),
	}
	rawTicket, err := json.Marshal(ticket)
	if err != nil {
		return "", "", err
	}
	if err := s.Store.Auths().PutSSOEphemeral(ctx, storage.SSOKindExchange, exchCode, string(rawTicket), ssoExchangeTTL); err != nil {
		return "", "", fmt.Errorf("保存 SSO 换票票据失败: %w", err)
	}
	return exchCode, pending.Redirect, nil
}

func consumeSSOExchange(ctx context.Context, s *Service, code string) (*argus.AuthLoginResponse, bool) {
	code = strings.TrimSpace(code)
	if code == "" || s == nil || s.Store == nil {
		return nil, false
	}
	raw, ok, err := s.Store.Auths().ConsumeSSOEphemeral(ctx, storage.SSOKindExchange, code)
	if err != nil {
		s.log().Warn("argus.auth.sso_exchange_failed", "error", err.Error())
		return nil, false
	}
	if !ok {
		return nil, false
	}
	var ticket ssoExchangeTicket
	if err := json.Unmarshal([]byte(raw), &ticket); err != nil || ticket.Token == "" {
		return nil, false
	}
	return &argus.AuthLoginResponse{
		Token: ticket.Token, Username: ticket.Username, Role: ticket.Role,
		Scope: ticket.Scope, ExpiresAt: ticket.ExpiresAt,
	}, true
}
