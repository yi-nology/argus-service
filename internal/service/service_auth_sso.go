// service_auth_sso.go —— 企业级 OIDC / GitLab / GitHub OAuth2 SSO 状态机与 PKCE 编排。
// IdP 协议交互与 JIT 建号见同包 service_auth_sso_idp.go。
package service

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	argus "github.com/yi-nology/argus/biz/model/argus"
	"github.com/yi-nology/argus/internal/storage"
)

const (
	ssoStateTTL      = 10 * time.Minute
	ssoExchangeTTL   = 60 * time.Second
	ssoMaxPending    = 2048
	ssoHTTPTimeout   = 10 * time.Second
	ssoMaxRespBytes  = 1 << 20
	ssoDiscoveryPath = "/.well-known/openid-configuration"
)

type ssoPendingState struct {
	verifier  string
	redirect  string
	expiresAt time.Time
}

type ssoExchangeTicket struct {
	resp      *argus.AuthLoginResponse
	expiresAt time.Time
}

type ssoEndpoints struct {
	authURL     string
	tokenURL    string
	userInfoURL string
	fetchedAt   time.Time
}

type ssoManager struct {
	mu        sync.Mutex
	httpCli   *http.Client
	states    map[string]ssoPendingState
	exchanges map[string]ssoExchangeTicket
	cached    *ssoEndpoints
}

func newSSOManager() *ssoManager {
	return &ssoManager{
		httpCli:   &http.Client{Timeout: ssoHTTPTimeout},
		states:    map[string]ssoPendingState{},
		exchanges: map[string]ssoExchangeTicket{},
	}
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
	if s.Cfg == nil || !s.Cfg.SSO.Enabled() {
		return "", errors.New("企业 SSO 未启用")
	}
	mgr := ssoManagerOf(s)
	ep, err := resolveSSOEndpoints(ctx, mgr, s.Cfg.SSO)
	if err != nil {
		return "", err
	}
	state, err := randomURLSafe(32)
	if err != nil {
		return "", err
	}
	verifier, err := randomURLSafe(32)
	if err != nil {
		return "", err
	}
	now := time.Now()
	mgr.mu.Lock()
	if len(mgr.states) >= ssoMaxPending {
		for k, v := range mgr.states {
			if now.After(v.expiresAt) {
				delete(mgr.states, k)
			}
		}
	}
	mgr.states[state] = ssoPendingState{
		verifier:  verifier,
		redirect:  safeSSORedirectPath(redirectPath),
		expiresAt: now.Add(ssoStateTTL),
	}
	mgr.mu.Unlock()

	u, err := url.Parse(ep.authURL)
	if err != nil {
		return "", err
	}
	q := u.Query()
	q.Set("response_type", "code")
	q.Set("client_id", s.Cfg.SSO.ClientID)
	q.Set("redirect_uri", s.Cfg.SSO.RedirectURL)
	q.Set("scope", s.Cfg.SSO.EffectiveScopes())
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
	mgr.mu.Lock()
	pending, ok := mgr.states[state]
	delete(mgr.states, state) // 一次性消费防重放
	mgr.mu.Unlock()
	if !ok || time.Now().After(pending.expiresAt) {
		return "", "", errors.New("SSO state 无效或已过期，请重新发起登录")
	}
	ep, err := resolveSSOEndpoints(ctx, mgr, s.Cfg.SSO)
	if err != nil {
		return "", "", err
	}
	accessTok, err := exchangeOAuthToken(ctx, mgr.httpCli, ep.tokenURL, s.Cfg.SSO, code, pending.verifier)
	if err != nil {
		return "", "", err
	}
	ident, err := fetchSSOIdentity(ctx, mgr.httpCli, ep.userInfoURL, accessTok)
	if err != nil {
		return "", "", err
	}
	if !ssoEmailDomainAllowed(ident.email, s.Cfg.SSO.AllowedDomains) {
		s.audit(ctx, "auth.sso_denied", "username", ident.username, "reason", "email_domain_denied")
		return "", "", errors.New("当前账号邮箱域名不在企业允许清单内")
	}
	u, err := findOrProvisionSSOUser(ctx, s.Store, ident.username, s.Cfg.SSO.EffectiveDefaultRole())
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
	mgr.mu.Lock()
	mgr.exchanges[exchCode] = ssoExchangeTicket{
		resp: &argus.AuthLoginResponse{
			Token: tok, Username: u.Username, Role: u.Role,
			Scope: storage.RoleToScope(u.Role), ExpiresAt: sess.ExpiresAt.Unix(),
		},
		expiresAt: time.Now().Add(ssoExchangeTTL),
	}
	mgr.mu.Unlock()
	return exchCode, pending.redirect, nil
}

func consumeSSOExchange(s *Service, code string) (*argus.AuthLoginResponse, bool) {
	code = strings.TrimSpace(code)
	if code == "" {
		return nil, false
	}
	mgr := ssoManagerOf(s)
	mgr.mu.Lock()
	ticket, ok := mgr.exchanges[code]
	delete(mgr.exchanges, code)
	mgr.mu.Unlock()
	if !ok || time.Now().After(ticket.expiresAt) || ticket.resp == nil {
		return nil, false
	}
	return ticket.resp, true
}
