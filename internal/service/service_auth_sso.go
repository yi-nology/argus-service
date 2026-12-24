// service_auth_sso.go —— 企业级 OIDC / GitLab / GitHub OAuth2 SSO 状态机与 PKCE 编排。
// IdP 协议交互与 JIT 建号见同包 service_auth_sso_idp.go。
package service

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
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
	// Binding 与发起登录浏览器 Cookie 中的随机值比对，防登录 CSRF。
	Binding string `json:"binding"`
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

// standardOIDCEnabled 判断是否为 oidc provider。配置校验（SSOConfig.Enabled）保证
// oidc 必须配置 issuer，始终走标准 Discovery，不再静默回退旧式 OAuth2。
func standardOIDCEnabled(cfg config.SSOConfig) bool {
	return strings.EqualFold(strings.TrimSpace(cfg.Provider), "oidc")
}

// standardOIDC 返回标准 OIDC 客户端（按配置指纹缓存，配置变更时重建）。
func (m *ssoManager) standardOIDC(cfg config.SSOConfig) (*oidc.Client, error) {
	// 配置指纹只含真正参与 OIDC 的字段：显式端点覆盖对 oidc provider 一律无效
	//（残留 ARGUS_SSO_AUTH_URL/TOKEN_URL/USERINFO_URL 不得影响客户端或触发重建）。
	fp := strings.Join([]string{
		cfg.IssuerURL, cfg.ClientID, cfg.ClientSecret, cfg.RedirectURL,
		cfg.EffectiveScopes(),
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
		// 不传 cfg.AuthURL/TokenURL/UserInfoURL：oidc provider 一律走 Discovery，
		// 残留显式端点 env 不得把授权/换票/userinfo 导向旧主机。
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

// ssoCallbackErrorCode RE2 约束 OP 回跳错误码：仅回显安全短码，不透传 error_description
// 等自由文本（防止把任意文案反射到登录页做钓鱼/伪造提示）。
var ssoCallbackErrorCode = regexp.MustCompile(`^[a-z][a-z0-9_]{0,39}$`)

func ssoCallbackErrorMessage(code string) string {
	code = strings.TrimSpace(code)
	if !ssoCallbackErrorCode.MatchString(code) {
		return "SSO 授权失败，请重新登录"
	}
	return "SSO 授权失败: " + code
}

// ssoBindingCookieName 发起登录浏览器绑定 Cookie 名（按 state 哈希隔离并发登录）。
func ssoBindingCookieName(state string) string {
	sum := sha256.Sum256([]byte("argus/sso/login\x00" + state))
	return "argus_sso_" + hex.EncodeToString(sum[:12])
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

// startSSOLogin 返回授权跳转地址、state 与浏览器绑定随机值（由路由写入绑定 Cookie）。
func startSSOLogin(s *Service, ctx context.Context, redirectPath string) (target, state, binding string, err error) {
	if s.Cfg == nil || !s.Cfg.SSO.Enabled() || s.Store == nil {
		return "", "", "", errors.New("企业 SSO 或存储未就绪")
	}
	state, err = randomURLSafe(32)
	if err != nil {
		return "", "", "", err
	}
	verifier, err := randomURLSafe(32)
	if err != nil {
		return "", "", "", err
	}
	binding, err = randomURLSafe(32)
	if err != nil {
		return "", "", "", err
	}
	mgr := ssoManagerOf(s)
	pending := ssoPendingState{
		Verifier: verifier,
		Redirect: safeSSORedirectPath(redirectPath),
		Binding:  binding,
	}
	if standardOIDCEnabled(s.Cfg.SSO) {
		nonce, nerr := randomURLSafe(32)
		if nerr != nil {
			return "", "", "", nerr
		}
		cli, cerr := mgr.standardOIDC(s.Cfg.SSO)
		if cerr != nil {
			return "", "", "", cerr
		}
		target, err = cli.AuthorizeURL(ctx, oidc.AuthRequest{State: state, Nonce: nonce, CodeVerifier: verifier})
		if err != nil {
			return "", "", "", err
		}
		pending.Nonce = nonce
	} else {
		ep, eerr := resolveSSOEndpoints(s.Cfg.SSO)
		if eerr != nil {
			return "", "", "", eerr
		}
		target, err = buildLegacyAuthorizeURL(ep.authURL, s.Cfg.SSO, state, verifier)
		if err != nil {
			return "", "", "", err
		}
	}
	raw, err := json.Marshal(pending)
	if err != nil {
		return "", "", "", err
	}
	if err := s.Store.Auths().PutSSOEphemeral(ctx, storage.SSOKindState, state, string(raw), ssoStateTTL); err != nil {
		return "", "", "", fmt.Errorf("保存 SSO state 失败: %w", err)
	}
	return target, state, binding, nil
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

func completeSSOCallback(s *Service, ctx context.Context, code, state, binding string) (ssoCode string, redirect string, err error) {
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
	// state 必须与发起登录浏览器 Cookie 中的随机绑定值一致（登录 CSRF 防护）。
	if pending.Binding == "" || binding == "" ||
		subtle.ConstantTimeCompare([]byte(pending.Binding), []byte(binding)) != 1 {
		return "", "", errors.New("SSO 登录会话无效或已过期，请重新发起登录")
	}
	var ident ssoUserIdentity
	var upstreamRefresh string
	if standardOIDCEnabled(s.Cfg.SSO) {
		cli, cerr := mgr.standardOIDC(s.Cfg.SSO)
		if cerr != nil {
			s.log().Warn("argus.auth.sso_oidc_client_failed", "error", cerr.Error())
			return "", "", errors.New("统一认证暂不可用，请稍后重试")
		}
		tok, oid, cerr := cli.ExchangeIdentity(ctx, oidc.ExchangeRequest{
			Code: code, CodeVerifier: pending.Verifier, Nonce: pending.Nonce,
		})
		if cerr != nil {
			s.log().Warn("argus.auth.sso_exchange_failed", "error", cerr.Error())
			return "", "", errors.New("统一认证换票失败，请重新登录")
		}
		upstreamRefresh = tok.RefreshToken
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
		ident, cerr = fetchSSOIdentity(ctx, mgr.httpCli, ep.userInfoURL, accessTok, legacySSOIssuer(s.Cfg.SSO))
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
	if upstreamRefresh != "" {
		if rerr := s.Store.Auths().SetSessionSSORefresh(ctx, sess.ID, upstreamRefresh); rerr != nil {
			s.log().Warn("argus.auth.sso_refresh_store_failed", "error", rerr.Error())
		}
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

// revokeUpstreamSSO 尽力撤销上游 OIDC 授权链（refresh_token 撤销整条 family）。
func revokeUpstreamSSO(s *Service, ctx context.Context, refreshToken string) {
	if s == nil || s.Cfg == nil || !standardOIDCEnabled(s.Cfg.SSO) || strings.TrimSpace(refreshToken) == "" {
		return
	}
	cli, err := ssoManagerOf(s).standardOIDC(s.Cfg.SSO)
	if err != nil {
		s.log().Warn("argus.auth.sso_revoke_client_failed", "error", err.Error())
		return
	}
	rctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := cli.RevokeToken(rctx, refreshToken, "refresh_token"); err != nil {
		s.log().Warn("argus.auth.sso_revoke_failed", "error", err.Error())
	}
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
