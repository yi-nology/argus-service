package oidc

import (
	"context"
	"net/url"
	"strings"
	"testing"
)

func TestStandardOIDCFullFlow(t *testing.T) {
	op := newFakeOP(t, nil)
	cli := op.client(t)
	ctx := context.Background()

	authURL, err := cli.AuthorizeURL(ctx, AuthRequest{
		State: "state-1", Nonce: "nonce-1", CodeVerifier: testVerifier(),
	})
	if err != nil {
		t.Fatalf("AuthorizeURL: %v", err)
	}
	u, err := url.Parse(authURL)
	if err != nil {
		t.Fatal(err)
	}
	if u.Scheme+"://"+u.Host+u.Path != op.issuer+"/authorize" {
		t.Fatalf("authorization_endpoint 异常: %s", authURL)
	}
	q := u.Query()
	if q.Get("response_type") != "code" || q.Get("client_id") != "argus-client" ||
		q.Get("redirect_uri") != op.redirectURI || q.Get("state") != "state-1" ||
		q.Get("nonce") != "nonce-1" || q.Get("code_challenge_method") != "S256" ||
		q.Get("code_challenge") != pkceS256Challenge(testVerifier()) ||
		!strings.Contains(q.Get("scope"), "openid") {
		t.Fatalf("授权参数不完整: %s", authURL)
	}

	op.arm("nonce-1", testVerifier())
	tok, ident, err := cli.ExchangeIdentity(ctx, ExchangeRequest{
		Code: "code-ok", CodeVerifier: testVerifier(), Nonce: "nonce-1",
	})
	if err != nil {
		t.Fatalf("ExchangeIdentity: %v", err)
	}
	if tok.Claims.Subject != "user-1" || tok.AccessToken != "access-1" || tok.RefreshToken != "refresh-1" {
		t.Fatalf("tokens 异常: %+v", tok)
	}
	if ident.Subject != "user-1" || ident.Username != "alice" || ident.Email != "alice@corp.example" {
		t.Fatalf("identity 异常: %+v", ident)
	}
	op.mu.Lock()
	defer op.mu.Unlock()
	if op.lastAuthMethod != "basic" {
		t.Fatalf("缺省应使用 client_secret_basic，实际 %q", op.lastAuthMethod)
	}
	if op.lastForm.Get("code_verifier") != testVerifier() {
		t.Fatalf("未提交 PKCE verifier: %v", op.lastForm)
	}
	if op.lastForm.Get("client_secret") != "" {
		t.Fatalf("Basic 认证不得同时在表单提交 client_secret: %v", op.lastForm)
	}
}

func TestExchangeTokenPostAuth(t *testing.T) {
	op := newFakeOP(t, func(op *fakeOP) {
		op.authMethods = []string{"client_secret_post"}
	})
	cli := op.client(t)
	ctx := context.Background()
	if _, err := cli.AuthorizeURL(ctx, AuthRequest{
		State: "s", Nonce: "n", CodeVerifier: testVerifier(),
	}); err != nil {
		t.Fatal(err)
	}
	op.arm("n", testVerifier())
	if _, _, err := cli.ExchangeIdentity(ctx, ExchangeRequest{
		Code: "code-ok", CodeVerifier: testVerifier(), Nonce: "n",
	}); err != nil {
		t.Fatalf("post 认证换票失败: %v", err)
	}
	op.mu.Lock()
	defer op.mu.Unlock()
	if op.lastAuthMethod != "post" || op.lastForm.Get("client_id") != op.clientID ||
		op.lastForm.Get("client_secret") != op.clientSecret {
		t.Fatalf("client_secret_post 参数异常: method=%s form=%v", op.lastAuthMethod, op.lastForm)
	}
}

func TestNewConfigValidation(t *testing.T) {
	cases := []Config{
		{ClientID: "c", RedirectURL: "http://x/cb"},
		{IssuerURL: "http://op", ClientID: "", RedirectURL: "http://x/cb"},
		{IssuerURL: "http://op", ClientID: "c", RedirectURL: "not-a-url"},
		{IssuerURL: "http://op", ClientID: "c", RedirectURL: "http://x/cb", Scopes: "profile email"},
		{IssuerURL: "ftp://op", ClientID: "c", RedirectURL: "http://x/cb"},
	}
	for i, cfg := range cases {
		if _, err := New(cfg); err == nil {
			t.Fatalf("case %d 期望配置校验失败: %+v", i, cfg)
		}
	}
}

func TestEndpointSchemeValidation(t *testing.T) {
	if _, err := New(Config{IssuerURL: "http://idp.example", ClientID: "c", RedirectURL: "https://rp.example/cb"}); err == nil {
		t.Fatal("非回环 http issuer 必须被拒绝")
	}
	if _, err := New(Config{IssuerURL: "http://127.0.0.1:9", ClientID: "c", RedirectURL: "http://argus.local/api/auth/sso/callback"}); err != nil {
		t.Fatalf("回环 http 测试地址应允许: %v", err)
	}
}

func TestAuthorizeURLValidation(t *testing.T) {
	op := newFakeOP(t, nil)
	cli := op.client(t)
	ctx := context.Background()
	bad := []AuthRequest{
		{State: "", Nonce: "n", CodeVerifier: testVerifier()},
		{State: "s", Nonce: "", CodeVerifier: testVerifier()},
		{State: "s", Nonce: "n", CodeVerifier: "too-short"},
		{State: "s", Nonce: "n", CodeVerifier: strings.Repeat("!", 43)},
	}
	for i, req := range bad {
		if _, err := cli.AuthorizeURL(ctx, req); err == nil {
			t.Fatalf("case %d 期望校验失败", i)
		}
	}
}

func TestRevokeTokenFlows(t *testing.T) {
	ctx := context.Background()

	// Basic 认证成功并携带 token/hint。
	op := newFakeOP(t, nil)
	cli := op.client(t)
	if err := cli.RevokeToken(ctx, "  ", "refresh_token"); err != nil {
		t.Fatalf("空 token 应为 no-op: %v", err)
	}
	if err := cli.RevokeToken(ctx, "refresh-1", "refresh_token"); err != nil {
		t.Fatalf("RevokeToken: %v", err)
	}
	op.mu.Lock()
	got := []any{op.revokeCalls, op.lastAuthMethod, op.revokeToken, op.revokeHint}
	op.mu.Unlock()
	if got[0].(int) != 1 || got[1] != "basic" || got[2] != "refresh-1" || got[3] != "refresh_token" {
		t.Fatalf("Basic 撤销请求异常: %v", got)
	}

	// 仅声明 client_secret_post 时走表单认证。
	opPost := newFakeOP(t, func(op *fakeOP) { op.authMethods = []string{"client_secret_post"} })
	if err := opPost.client(t).RevokeToken(ctx, "refresh-2", "refresh_token"); err != nil {
		t.Fatalf("post 撤销失败: %v", err)
	}
	opPost.mu.Lock()
	postMethod, postForm := opPost.lastAuthMethod, opPost.lastForm
	opPost.mu.Unlock()
	if postMethod != "post" || postForm.Get("token") != "refresh-2" || postForm.Get("client_secret") != "argus-secret" {
		t.Fatalf("post 撤销参数异常: method=%s form=%v", postMethod, postForm)
	}

	// 端点 5xx 返回错误。
	opErr := newFakeOP(t, func(op *fakeOP) { op.revokeStatus = 503 })
	if err := opErr.client(t).RevokeToken(ctx, "refresh-3", ""); err == nil {
		t.Fatal("撤销端点 503 应返回错误")
	}

	// 错误客户端凭据返回错误。
	opAuth := newFakeOP(t, nil)
	badCli, err := New(Config{
		IssuerURL: opAuth.issuer, ClientID: "argus-client", ClientSecret: "wrong",
		RedirectURL: opAuth.redirectURI,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := badCli.RevokeToken(ctx, "refresh-4", ""); err == nil {
		t.Fatal("401 应返回错误")
	}

	// discovery 未声明 revocation_endpoint：静默跳过（兼容旧 OP）。
	opNoRevoke := newFakeOP(t, func(op *fakeOP) { op.disableRevocation = true })
	if err := opNoRevoke.client(t).RevokeToken(ctx, "refresh-5", "refresh_token"); err != nil {
		t.Fatalf("无撤销端点应返回 nil: %v", err)
	}
	opNoRevoke.mu.Lock()
	calls := opNoRevoke.revokeCalls
	opNoRevoke.mu.Unlock()
	if calls != 0 {
		t.Fatalf("无撤销端点不应发请求: calls=%d", calls)
	}

	// 非 HTTPS 的 revocation_endpoint 被丢弃。
	opBad := newFakeOP(t, func(op *fakeOP) {
		op.discoveryMutate = func(doc map[string]any) { doc["revocation_endpoint"] = "http://evil.example/revoke" }
	})
	if err := opBad.client(t).RevokeToken(ctx, "refresh-6", ""); err != nil {
		t.Fatalf("非 HTTPS 撤销端点应被忽略: %v", err)
	}
}

func TestEndpointSchemeValidationMore(t *testing.T) {
	bad := []Config{
		{IssuerURL: "http://idp.example", ClientID: "c", RedirectURL: "https://rp/cb"},
		{IssuerURL: "https://", ClientID: "c", RedirectURL: "https://rp/cb"},
		{IssuerURL: "https://user:pass@idp.example", ClientID: "c", RedirectURL: "https://rp/cb"},
		{IssuerURL: "https://idp.example", ClientID: "c", RedirectURL: "https://rp/cb", AuthURL: "http://idp.example/authorize"},
		{IssuerURL: "https://idp.example", ClientID: "c", RedirectURL: "https://rp/cb", TokenURL: "http://idp.example/token"},
		{IssuerURL: "https://idp.example", ClientID: "c", RedirectURL: "https://rp/cb", UserInfoURL: "http://idp.example/userinfo"},
	}
	for i, cfg := range bad {
		if _, err := New(cfg); err == nil {
			t.Fatalf("case %d 应被拒绝: %+v", i, cfg)
		}
	}
}

// TestExplicitEndpointOverridesRejected 标准 OIDC 不接受显式端点覆盖（#315）：
// auth/token/userinfo/jwks 任一非空都应 fail-closed，不能静默改道旧主机。
func TestExplicitEndpointOverridesRejected(t *testing.T) {
	base := Config{IssuerURL: "https://idp.example", ClientID: "c", RedirectURL: "https://rp/cb"}
	cases := []struct {
		name string
		mut  func(*Config)
	}{
		{"auth_url", func(c *Config) { c.AuthURL = "https://old.example/authorize" }},
		{"token_url", func(c *Config) { c.TokenURL = "https://old.example/token" }},
		{"userinfo_url", func(c *Config) { c.UserInfoURL = "https://old.example/userinfo" }},
		{"jwks_url", func(c *Config) { c.JWKSURL = "https://old.example/jwks" }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := base
			tc.mut(&cfg)
			if _, err := New(cfg); err == nil {
				t.Fatalf("显式端点覆盖 %s 应被拒绝", tc.name)
			}
		})
	}
}

func TestJWKSRefreshOnUnknownKid(t *testing.T) {
	op := newFakeOP(t, nil)
	cli := op.client(t)
	ctx := context.Background()
	op.arm("n1", testVerifier())
	if _, _, err := cli.ExchangeIdentity(ctx, ExchangeRequest{
		Code: "code-ok", CodeVerifier: testVerifier(), Nonce: "n1",
	}); err != nil {
		t.Fatalf("首轮换票失败: %v", err)
	}
	if err := op.rotateTo("kid-2"); err != nil {
		t.Fatal(err)
	}
	op.arm("n2", testVerifier())
	if _, _, err := cli.ExchangeIdentity(ctx, ExchangeRequest{
		Code: "code-ok", CodeVerifier: testVerifier(), Nonce: "n2",
	}); err != nil {
		t.Fatalf("轮换后换票失败（应触发 JWKS 刷新）: %v", err)
	}
	op.mu.Lock()
	calls := op.jwksCalls
	op.mu.Unlock()
	if calls < 2 {
		t.Fatalf("未知 kid 应强制刷新 JWKS，实际拉取 %d 次", calls)
	}
}
