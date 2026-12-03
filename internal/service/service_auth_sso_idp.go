// service_auth_sso_idp.go —— 企业 SSO IdP 协议交互（OIDC Discovery / Token 换票 / UserInfo / JIT 建号）。
package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/yi-nology/argus/internal/config"
	"github.com/yi-nology/argus/internal/storage"
)

type ssoUserIdentity struct {
	username string
	email    string
}

func resolveSSOEndpoints(ctx context.Context, mgr *ssoManager, cfg config.SSOConfig) (ssoEndpoints, error) {
	ep := ssoEndpoints{
		authURL:     cfg.AuthURL,
		tokenURL:    cfg.TokenURL,
		userInfoURL: cfg.UserInfoURL,
	}
	if ep.authURL != "" && ep.tokenURL != "" && ep.userInfoURL != "" {
		return ep, nil
	}
	switch cfg.Provider {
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
	case "oidc":
		mgr.mu.Lock()
		if mgr.cached != nil && time.Since(mgr.cached.fetchedAt) < 30*time.Minute {
			c := *mgr.cached
			mgr.mu.Unlock()
			return c, nil
		}
		mgr.mu.Unlock()
		discURL := strings.TrimRight(cfg.IssuerURL, "/") + ssoDiscoveryPath
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, discURL, nil)
		if err != nil {
			return ssoEndpoints{}, err
		}
		res, err := mgr.httpCli.Do(req)
		if err != nil {
			return ssoEndpoints{}, fmt.Errorf("sso discovery 请求失败: %w", err)
		}
		defer func() { _ = res.Body.Close() }()
		if res.StatusCode != http.StatusOK {
			return ssoEndpoints{}, fmt.Errorf("sso discovery HTTP %d", res.StatusCode)
		}
		var doc struct {
			AuthorizationEndpoint string `json:"authorization_endpoint"`
			TokenEndpoint         string `json:"token_endpoint"`
			UserinfoEndpoint      string `json:"userinfo_endpoint"`
		}
		if err := json.NewDecoder(io.LimitReader(res.Body, ssoMaxRespBytes)).Decode(&doc); err != nil {
			return ssoEndpoints{}, fmt.Errorf("sso discovery JSON 解析失败: %w", err)
		}
		if ep.authURL == "" {
			ep.authURL = doc.AuthorizationEndpoint
		}
		if ep.tokenURL == "" {
			ep.tokenURL = doc.TokenEndpoint
		}
		if ep.userInfoURL == "" {
			ep.userInfoURL = doc.UserinfoEndpoint
		}
		if ep.authURL == "" || ep.tokenURL == "" || ep.userInfoURL == "" {
			return ssoEndpoints{}, errors.New("sso discovery 缺少必须的端点字段")
		}
		ep.fetchedAt = time.Now()
		mgr.mu.Lock()
		mgr.cached = &ep
		mgr.mu.Unlock()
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
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, tokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	res, err := cli.Do(req)
	if err != nil {
		return "", fmt.Errorf("SSO 换取令牌失败: %w", err)
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return "", fmt.Errorf("SSO 令牌端点返回 HTTP %d", res.StatusCode)
	}
	var body struct {
		AccessToken string `json:"access_token"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, ssoMaxRespBytes)).Decode(&body); err != nil {
		return "", fmt.Errorf("SSO 令牌响应解析失败: %w", err)
	}
	if strings.TrimSpace(body.AccessToken) == "" {
		return "", errors.New("SSO 令牌响应缺少 access_token")
	}
	return body.AccessToken, nil
}

func fetchSSOIdentity(ctx context.Context, cli *http.Client, userInfoURL, accessToken string) (ssoUserIdentity, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, userInfoURL, nil)
	if err != nil {
		return ssoUserIdentity{}, err
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("Accept", "application/json")
	res, err := cli.Do(req)
	if err != nil {
		return ssoUserIdentity{}, fmt.Errorf("SSO 获取用户信息失败: %w", err)
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return ssoUserIdentity{}, fmt.Errorf("SSO 用户信息端点返回 HTTP %d", res.StatusCode)
	}
	var raw map[string]any
	if err := json.NewDecoder(io.LimitReader(res.Body, ssoMaxRespBytes)).Decode(&raw); err != nil {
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
			sum := sha256.Sum256([]byte(sub))
			uname = "sso-" + hex.EncodeToString(sum[:6])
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

func findOrProvisionSSOUser(ctx context.Context, st *storage.Store, username, defaultRole string) (*storage.User, error) {
	u, err := st.Auths().GetUserByUsername(ctx, username)
	if err == nil && u != nil {
		return u, nil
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
		Username:     username,
		Role:         defaultRole,
		Salt:         salt,
		PasswordHash: storage.HashPassword(salt, randPwd),
	}
	if cerr := st.Auths().CreateUser(ctx, created); cerr != nil {
		return nil, cerr
	}
	return created, nil
}
