// service_auth_sso_idp.go —— 传统 OAuth2 SSO IdP 协议交互（GitLab/GitHub 或显式端点覆盖）与 JIT 建号。
// 标准 OIDC 协议面已抽至 internal/oidc。
package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/oekit/pkg/encoding"
	"github.com/oekit/pkg/httpjson"

	"github.com/yi-nology/argus/internal/config"
	"github.com/yi-nology/argus/internal/storage"
)

type ssoUserIdentity struct {
	username string
	email    string
	// issuer/subject 标准 OIDC 稳定身份（(iss, sub)）；传统 OAuth2 流程为空。
	issuer  string
	subject string
}

func resolveSSOEndpoints(cfg config.SSOConfig) (ssoEndpoints, error) {
	ep := ssoEndpoints{
		authURL:     cfg.AuthURL,
		tokenURL:    cfg.TokenURL,
		userInfoURL: cfg.UserInfoURL,
	}
	provider := strings.ToLower(strings.TrimSpace(cfg.Provider))
	if provider == "oidc" {
		// oidc 只走 Discovery 标准流程，禁止用显式端点静默降级为非 OIDC OAuth2。
		return ssoEndpoints{}, errors.New("oidc provider 必须配置 issuer 并使用标准 OIDC")
	}
	if ep.authURL != "" && ep.tokenURL != "" && ep.userInfoURL != "" {
		return ep, nil
	}
	switch provider {
	case "gitlab":
		base := strings.TrimRight(cfg.IssuerURL, "/")
		if ep.authURL == "" {
			ep.authURL = base + "/oauth/authorize"
		}
		if ep.tokenURL == "" {
			ep.tokenURL = base + "/oauth/token"
		}
		if ep.userInfoURL == "" {
			ep.userInfoURL = base + "/api/v4/user"
		}
		return ep, nil
	case "github":
		if ep.authURL == "" {
			ep.authURL = "https://github.com/login/oauth/authorize"
		}
		if ep.tokenURL == "" {
			ep.tokenURL = "https://github.com/login/oauth/access_token"
		}
		if ep.userInfoURL == "" {
			ep.userInfoURL = "https://api.github.com/user"
		}
		return ep, nil
	default:
		return ssoEndpoints{}, errors.New("未启用或不支持的 SSO provider")
	}
}

func exchangeOAuthToken(ctx context.Context, cli *http.Client, tokenURL string, cfg config.SSOConfig, code, verifier string) (string, error) {
	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("code", code)
	form.Set("redirect_uri", cfg.RedirectURL)
	form.Set("client_id", cfg.ClientID)
	if cfg.ClientSecret != "" {
		form.Set("client_secret", cfg.ClientSecret)
	}
	form.Set("code_verifier", verifier)
	res, err := httpjson.DoRaw(ctx, cli, httpjson.Request{
		Method: http.MethodPost,
		URL:    tokenURL,
		Body:   []byte(form.Encode()),
		Header: func(h http.Header) {
			h.Set("Content-Type", "application/x-www-form-urlencoded")
			h.Set("Accept", "application/json")
		},
	}, ssoMaxRespBytes)
	if err != nil {
		return "", fmt.Errorf("SSO 换取令牌失败: %w", err)
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return "", fmt.Errorf("SSO 令牌端点返回 HTTP %d", res.StatusCode)
	}
	if res.Truncated {
		return "", fmt.Errorf("SSO 令牌响应超过 %d 字节上限", ssoMaxRespBytes)
	}
	var body struct {
		AccessToken string `json:"access_token"`
	}
	if err := json.Unmarshal(res.Body, &body); err != nil {
		return "", fmt.Errorf("SSO 令牌响应解析失败: %w", err)
	}
	if strings.TrimSpace(body.AccessToken) == "" {
		return "", errors.New("SSO 令牌响应缺少 access_token")
	}
	return body.AccessToken, nil
}

func fetchSSOIdentity(ctx context.Context, cli *http.Client, userInfoURL, accessToken string) (ssoUserIdentity, error) {
	res, err := httpjson.DoRaw(ctx, cli, httpjson.Request{
		Method: http.MethodGet,
		URL:    userInfoURL,
		Header: func(h http.Header) {
			h.Set("Authorization", "Bearer "+accessToken)
			h.Set("Accept", "application/json")
		},
	}, ssoMaxRespBytes)
	if err != nil {
		return ssoUserIdentity{}, fmt.Errorf("SSO 获取用户信息失败: %w", err)
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return ssoUserIdentity{}, fmt.Errorf("SSO 用户信息端点返回 HTTP %d", res.StatusCode)
	}
	if res.Truncated {
		return ssoUserIdentity{}, fmt.Errorf("SSO 用户信息响应超过 %d 字节上限", ssoMaxRespBytes)
	}
	var raw map[string]any
	if err := json.Unmarshal(res.Body, &raw); err != nil {
		return ssoUserIdentity{}, fmt.Errorf("SSO 用户信息解析失败: %w", err)
	}
	strField := func(keys ...string) string {
		for _, k := range keys {
			if v, ok := raw[k].(string); ok && strings.TrimSpace(v) != "" {
				return strings.TrimSpace(v)
			}
		}
		return ""
	}
	email := strField("email")
	uname := strField("preferred_username", "username", "login", "nickname")
	if uname == "" && email != "" {
		uname, _, _ = strings.Cut(email, "@")
	}
	if uname == "" {
		if sub := strField("sub"); sub != "" {
			uname = "sso-" + encoding.Sha256(sub)[:12] // 前 6 字节 hex = 12 字符
		}
	}
	if uname == "" {
		return ssoUserIdentity{}, errors.New("SSO 用户信息缺少可识别用户名")
	}
	return ssoUserIdentity{username: uname, email: email}, nil
}

func ssoEmailDomainAllowed(email string, allowed []string) bool {
	if len(allowed) == 0 {
		return true
	}
	_, domain, ok := strings.Cut(strings.ToLower(strings.TrimSpace(email)), "@")
	if !ok || domain == "" {
		return false
	}
	for _, a := range allowed {
		if strings.EqualFold(a, domain) {
			return true
		}
	}
	return false
}

func findOrProvisionSSOUser(ctx context.Context, st *storage.Store, ident ssoUserIdentity, defaultRole string) (*storage.User, error) {
	auths := st.Auths()
	issuer, subject := strings.TrimSpace(ident.issuer), strings.TrimSpace(ident.subject)
	subjectBound := issuer != "" && subject != ""
	if subjectBound {
		// (iss, sub) 优先：稳定身份命中的账号直接复用（preferred_username 变更不影响）。
		if u, err := auths.GetUserBySSOSubject(ctx, issuer, subject); err == nil && u != nil {
			return u, nil
		} else if !errors.Is(err, storage.ErrNotFound) {
			return nil, err
		}
	}
	u, err := auths.GetUserByUsername(ctx, ident.username)
	if err == nil && u != nil {
		if !subjectBound {
			return u, nil
		}
		if u.SSOIssuer == issuer && u.SSOSubject == subject {
			return u, nil
		}
		if u.SSOIssuer != "" || u.SSOSubject != "" {
			return nil, errors.New("该账号已绑定其他 SSO 身份")
		}
		// 同名存量本地账号禁止按用户名自动首绑：跨系统用户名碰撞可能冒领本地特权账号。
		// 需要绑定时由管理员显式执行 `argus admin bind-sso`（见 docs/ops/sso-oidc.md）。
		return nil, errors.New("该用户名已被本地账号占用，无法自动绑定；请联系管理员绑定 SSO 身份或改用本地登录")
	}
	if !errors.Is(err, storage.ErrNotFound) {
		return nil, err
	}
	salt, err := storage.RandomSalt()
	if err != nil {
		return nil, err
	}
	randPwd, err := storage.GenerateStrongPassword()
	if err != nil {
		return nil, err
	}
	created := &storage.User{
		Username:     ident.username,
		Role:         defaultRole,
		Salt:         salt,
		PasswordHash: storage.HashPassword(salt, randPwd),
		SSOIssuer:    issuer,
		SSOSubject:   subject,
	}
	if cerr := auths.CreateUser(ctx, created); cerr != nil {
		// 并发首登竞争：另一请求可能已按同一 (iss, sub) 建号。
		if subjectBound {
			if u2, gerr := auths.GetUserBySSOSubject(ctx, issuer, subject); gerr == nil && u2 != nil {
				return u2, nil
			}
		}
		return nil, cerr
	}
	return created, nil
}
