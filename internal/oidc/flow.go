package oidc

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/oekit/pkg/encoding"
	"github.com/oekit/pkg/httpjson"
)

// AuthRequest 一次授权跳转所需的一次性参数（state/nonce/PKCE verifier 由调用方持有）。
type AuthRequest struct {
	State        string
	Nonce        string
	CodeVerifier string
}

// ExchangeRequest 回调换票所需参数（与发起登录时保存的 state 上下文对应）。
type ExchangeRequest struct {
	Code         string
	CodeVerifier string
	Nonce        string
}

// Tokens 标准 OIDC 令牌响应（仅保留协议字段）。
type Tokens struct {
	AccessToken  string
	TokenType    string
	RefreshToken string
	IDToken      string
	ExpiresIn    int64
	Scope        string
	Claims       Claims
}

// UserInfo 标准 UserInfo 载荷子集。
type UserInfo struct {
	Subject           string
	PreferredUsername string
	Nickname          string
	Email             string
}

// Identity 由已验签 ID Token + UserInfo 合并出的本地登录身份。
type Identity struct {
	Subject  string
	Username string
	Email    string
}

// AuthorizeURL 生成标准授权码 + PKCE S256 跳转地址。
func (c *Client) AuthorizeURL(ctx context.Context, req AuthRequest) (string, error) {
	if strings.TrimSpace(req.State) == "" {
		return "", errors.New("oidc: state 不能为空")
	}
	if strings.TrimSpace(req.Nonce) == "" {
		return "", errors.New("oidc: nonce 不能为空")
	}
	if err := validateCodeVerifier(req.CodeVerifier); err != nil {
		return "", err
	}
	ep, err := c.endpoints(ctx)
	if err != nil {
		return "", err
	}
	u, err := url.Parse(ep.authorizationURL)
	if err != nil {
		return "", fmt.Errorf("oidc: authorization_endpoint 非法: %w", err)
	}
	q := u.Query()
	q.Set("response_type", "code")
	q.Set("client_id", c.cfg.ClientID)
	q.Set("redirect_uri", c.cfg.RedirectURL)
	q.Set("scope", c.cfg.Scopes)
	q.Set("state", req.State)
	q.Set("nonce", req.Nonce)
	q.Set("code_challenge", pkceS256Challenge(req.CodeVerifier))
	q.Set("code_challenge_method", "S256")
	u.RawQuery = q.Encode()
	return u.String(), nil
}

// Exchange 用授权码 + PKCE verifier 换票，并校验 ID Token 的 RS256 签名与声明。
func (c *Client) Exchange(ctx context.Context, req ExchangeRequest) (*Tokens, error) {
	if strings.TrimSpace(req.Code) == "" {
		return nil, errors.New("oidc: 授权码不能为空")
	}
	if err := validateCodeVerifier(req.CodeVerifier); err != nil {
		return nil, err
	}
	if strings.TrimSpace(req.Nonce) == "" {
		return nil, errors.New("oidc: nonce 不能为空")
	}
	ep, err := c.endpoints(ctx)
	if err != nil {
		return nil, err
	}
	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("code", req.Code)
	form.Set("redirect_uri", c.cfg.RedirectURL)
	form.Set("code_verifier", req.CodeVerifier)
	useBasic := ep.tokenAuthMethod != "post"
	if !useBasic {
		form.Set("client_id", c.cfg.ClientID)
		form.Set("client_secret", c.cfg.ClientSecret)
	}
	var basicAuth string
	if useBasic {
		// RFC 6749 §2.3.1：client_id/client_secret 各自 form-urlencode 后冒号拼接再 Base64。
		cred := url.QueryEscape(c.cfg.ClientID) + ":" + url.QueryEscape(c.cfg.ClientSecret)
		basicAuth = "Basic " + base64.StdEncoding.EncodeToString([]byte(cred))
	}
	raw, err := httpjson.DoRaw(ctx, c.http, httpjson.Request{
		Method: http.MethodPost,
		URL:    ep.tokenURL,
		Body:   []byte(form.Encode()),
		Header: func(h http.Header) {
			h.Set("Content-Type", "application/x-www-form-urlencoded")
			h.Set("Accept", "application/json")
			if basicAuth != "" {
				h.Set("Authorization", basicAuth)
			}
		},
	}, maxResponseBytes)
	if err != nil {
		return nil, fmt.Errorf("oidc: 令牌端点请求失败: %w", err)
	}
	if raw.StatusCode < 200 || raw.StatusCode >= 300 {
		var oerr struct {
			Error            string `json:"error"`
			ErrorDescription string `json:"error_description"`
		}
		_ = json.Unmarshal(raw.Body, &oerr)
		if oerr.Error != "" {
			return nil, fmt.Errorf("oidc: 令牌端点 HTTP %d: %s %s", raw.StatusCode, oerr.Error, oerr.ErrorDescription)
		}
		return nil, fmt.Errorf("oidc: 令牌端点 HTTP %d", raw.StatusCode)
	}
	if raw.Truncated {
		return nil, fmt.Errorf("oidc: 令牌响应超过 %d 字节上限", maxResponseBytes)
	}
	var tr struct {
		AccessToken  string `json:"access_token"`
		TokenType    string `json:"token_type"`
		ExpiresIn    int64  `json:"expires_in"`
		Scope        string `json:"scope"`
		RefreshToken string `json:"refresh_token"`
		IDToken      string `json:"id_token"`
	}
	if err := json.Unmarshal(raw.Body, &tr); err != nil {
		return nil, fmt.Errorf("oidc: 令牌响应 JSON 解析失败: %w", err)
	}
	if strings.TrimSpace(tr.AccessToken) == "" {
		return nil, errors.New("oidc: 令牌响应缺少 access_token")
	}
	if tr.TokenType != "" && !strings.EqualFold(tr.TokenType, "Bearer") {
		return nil, fmt.Errorf("oidc: 不支持的 token_type %q", tr.TokenType)
	}
	if strings.TrimSpace(tr.IDToken) == "" {
		return nil, errors.New("oidc: 令牌响应缺少 id_token")
	}
	claims, err := c.verifyIDToken(ctx, ep.jwksURL, tr.IDToken, req.Nonce)
	if err != nil {
		return nil, err
	}
	return &Tokens{
		AccessToken:  tr.AccessToken,
		TokenType:    firstNonEmpty(tr.TokenType, "Bearer"),
		RefreshToken: tr.RefreshToken,
		IDToken:      tr.IDToken,
		ExpiresIn:    tr.ExpiresIn,
		Scope:        tr.Scope,
		Claims:       claims,
	}, nil
}

// UserInfo 以 access_token 调用标准 UserInfo 端点。
func (c *Client) UserInfo(ctx context.Context, accessToken string) (UserInfo, error) {
	if strings.TrimSpace(accessToken) == "" {
		return UserInfo{}, errors.New("oidc: access_token 不能为空")
	}
	ep, err := c.endpoints(ctx)
	if err != nil {
		return UserInfo{}, err
	}
	resp, err := httpjson.DoRaw(ctx, c.http, httpjson.Request{
		Method: http.MethodGet,
		URL:    ep.userInfoURL,
		Header: func(h http.Header) {
			h.Set("Authorization", "Bearer "+accessToken)
			h.Set("Accept", "application/json")
		},
	}, maxResponseBytes)
	if err != nil {
		return UserInfo{}, fmt.Errorf("oidc: userinfo 请求失败: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return UserInfo{}, fmt.Errorf("oidc: userinfo HTTP %d", resp.StatusCode)
	}
	if resp.Truncated {
		return UserInfo{}, fmt.Errorf("oidc: userinfo 响应超过 %d 字节上限", maxResponseBytes)
	}
	var raw struct {
		Sub               string `json:"sub"`
		PreferredUsername string `json:"preferred_username"`
		Nickname          string `json:"nickname"`
		Email             string `json:"email"`
	}
	if err := json.Unmarshal(resp.Body, &raw); err != nil {
		return UserInfo{}, fmt.Errorf("oidc: userinfo JSON 解析失败: %w", err)
	}
	if strings.TrimSpace(raw.Sub) == "" {
		return UserInfo{}, errors.New("oidc: userinfo 缺少 sub")
	}
	return UserInfo{
		Subject:           strings.TrimSpace(raw.Sub),
		PreferredUsername: strings.TrimSpace(raw.PreferredUsername),
		Nickname:          strings.TrimSpace(raw.Nickname),
		Email:             strings.TrimSpace(raw.Email),
	}, nil
}

// RevokeToken 按 RFC 7009 撤销令牌（refresh_token 会撤销整条授权链）。
// discovery 未声明 revocation_endpoint 时静默跳过，不阻断本地登出。
func (c *Client) RevokeToken(ctx context.Context, token, tokenTypeHint string) error {
	token = strings.TrimSpace(token)
	if token == "" {
		return nil
	}
	ep, err := c.endpoints(ctx)
	if err != nil {
		return err
	}
	if ep.revocationURL == "" {
		return nil
	}
	form := url.Values{}
	form.Set("token", token)
	if tokenTypeHint != "" {
		form.Set("token_type_hint", tokenTypeHint)
	}
	useBasic := ep.tokenAuthMethod != "post"
	if !useBasic {
		form.Set("client_id", c.cfg.ClientID)
		form.Set("client_secret", c.cfg.ClientSecret)
	}
	var basicAuth string
	if useBasic {
		cred := url.QueryEscape(c.cfg.ClientID) + ":" + url.QueryEscape(c.cfg.ClientSecret)
		basicAuth = "Basic " + base64.StdEncoding.EncodeToString([]byte(cred))
	}
	resp, err := httpjson.DoRaw(ctx, c.http, httpjson.Request{
		Method: http.MethodPost,
		URL:    ep.revocationURL,
		Body:   []byte(form.Encode()),
		Header: func(h http.Header) {
			h.Set("Content-Type", "application/x-www-form-urlencoded")
			h.Set("Accept", "application/json")
			if basicAuth != "" {
				h.Set("Authorization", basicAuth)
			}
		},
	}, maxResponseBytes)
	if err != nil {
		return fmt.Errorf("oidc: 撤销端点请求失败: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("oidc: 撤销端点 HTTP %d", resp.StatusCode)
	}
	return nil
}

// ExchangeIdentity 完成换票 + UserInfo，并校验 sub 一致后合并本地身份字段。
func (c *Client) ExchangeIdentity(ctx context.Context, req ExchangeRequest) (*Tokens, Identity, error) {
	tok, err := c.Exchange(ctx, req)
	if err != nil {
		return nil, Identity{}, err
	}
	info, err := c.UserInfo(ctx, tok.AccessToken)
	if err != nil {
		return nil, Identity{}, err
	}
	if info.Subject != tok.Claims.Subject {
		return nil, Identity{}, errors.New("oidc: userinfo sub 与 ID Token 不一致")
	}
	ident := Identity{
		Subject: tok.Claims.Subject,
		Email:   firstNonEmpty(info.Email, tok.Claims.Email),
	}
	ident.Username = firstNonEmpty(info.PreferredUsername, info.Nickname, tok.Claims.PreferredUsername, tok.Claims.Nickname)
	if ident.Username == "" && ident.Email != "" {
		ident.Username, _, _ = strings.Cut(ident.Email, "@")
	}
	if ident.Username == "" {
		ident.Username = "sso-" + encoding.Sha256(ident.Subject)[:12] // 前 6 字节 hex = 12 字符
	}
	return tok, ident, nil
}

func validateCodeVerifier(v string) error {
	if len(v) < 43 || len(v) > 128 {
		return errors.New("oidc: PKCE code_verifier 长度须在 43-128 之间")
	}
	for _, r := range v {
		if (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') ||
			r == '-' || r == '.' || r == '_' || r == '~' {
			continue
		}
		return errors.New("oidc: PKCE code_verifier 含非法字符")
	}
	return nil
}

// pkceS256Challenge RFC 7636 §4.2：BASE64URL(SHA256(ASCII(verifier)))，无填充。
func pkceS256Challenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}
