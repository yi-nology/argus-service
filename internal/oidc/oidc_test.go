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
