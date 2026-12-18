package oidc

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"net/http"
	"strings"
	"testing"
)

func runExchange(t *testing.T, op *fakeOP, nonce string) error {
	t.Helper()
	cli := op.client(t)
	ctx := context.Background()
	if _, err := cli.AuthorizeURL(ctx, AuthRequest{
		State: "state-x", Nonce: nonce, CodeVerifier: testVerifier(),
	}); err != nil {
		return err
	}
	op.arm(nonce, testVerifier())
	_, _, err := cli.ExchangeIdentity(ctx, ExchangeRequest{
		Code: "code-ok", CodeVerifier: testVerifier(), Nonce: nonce,
	})
	return err
}

func TestStandardOIDCNegativeChecks(t *testing.T) {
	cases := []struct {
		name    string
		mutate  func(*fakeOP)
		nonce   string
		wantSub string
	}{
		{
			name: "discovery issuer 不匹配",
			mutate: func(op *fakeOP) {
				op.discoveryMutate = func(doc map[string]any) { doc["issuer"] = "http://evil.example" }
			},
			nonce: "n", wantSub: "issuer 不匹配",
		},
		{
			name: "discovery 未声明 S256",
			mutate: func(op *fakeOP) {
				op.discoveryMutate = func(doc map[string]any) {
					doc["code_challenge_methods_supported"] = []string{"plain"}
				}
			},
			nonce: "n", wantSub: "S256",
		},
		{
			name: "discovery 未声明 RS256",
			mutate: func(op *fakeOP) {
				op.discoveryMutate = func(doc map[string]any) {
					doc["id_token_signing_alg_values_supported"] = []string{"HS256"}
				}
			},
			nonce: "n", wantSub: "RS256",
		},
		{
			name: "ID Token nonce 不匹配",
			mutate: func(op *fakeOP) {
				op.tokenClaimMutate = func(c map[string]any) { c["nonce"] = "other-nonce" }
			},
			nonce: "n", wantSub: "nonce 不匹配",
		},
		{
			name: "ID Token aud 不匹配",
			mutate: func(op *fakeOP) {
				op.tokenClaimMutate = func(c map[string]any) { c["aud"] = "other-client" }
			},
			nonce: "n", wantSub: "aud",
		},
		{
			name: "ID Token 已过期",
			mutate: func(op *fakeOP) {
				op.tokenClaimMutate = func(c map[string]any) { c["exp"] = 1 }
			},
			nonce: "n", wantSub: "已过期",
		},
		{
			name: "ID Token issuer 不匹配",
			mutate: func(op *fakeOP) {
				op.tokenClaimMutate = func(c map[string]any) { c["iss"] = "http://evil.example" }
			},
			nonce: "n", wantSub: "issuer 不匹配",
		},
		{
			name: "ID Token azp 不匹配",
			mutate: func(op *fakeOP) {
				op.tokenClaimMutate = func(c map[string]any) { c["azp"] = "other-client" }
			},
			nonce: "n", wantSub: "azp",
		},
		{
			name: "拒绝 alg=none",
			mutate: func(op *fakeOP) {
				op.headerAlg = "none"
			},
			nonce: "n", wantSub: "签名算法",
		},
		{
			name: "拒绝 HS256 算法混淆",
			mutate: func(op *fakeOP) {
				op.headerAlg = "HS256"
			},
			nonce: "n", wantSub: "签名算法",
		},
		{
			name: "缺少 kid",
			mutate: func(op *fakeOP) {
				op.omitKid = true
			},
			nonce: "n", wantSub: "kid",
		},
		{
			name: "签名校验失败",
			mutate: func(op *fakeOP) {
				op.mutateSignKeyDifferent(t)
			},
			nonce: "n", wantSub: "签名校验失败",
		},
		{
			name: "未知 kid",
			mutate: func(op *fakeOP) {
				op.mu.Lock()
				op.kid = "missing-kid"
				op.mu.Unlock()
			},
			nonce: "n", wantSub: "JWKS",
		},
		{
			name: "令牌响应缺少 id_token",
			mutate: func(op *fakeOP) {
				op.omitIDToken = true
			},
			nonce: "n", wantSub: "缺少 id_token",
		},
		{
			name: "令牌端点返回错误",
			mutate: func(op *fakeOP) {
				op.tokenStatus = http.StatusBadRequest
				op.tokenErrBody = `{"error":"invalid_grant","error_description":"bad code"}`
			},
			nonce: "n", wantSub: "invalid_grant",
		},
		{
			name: "userinfo sub 与 ID Token 不一致",
			mutate: func(op *fakeOP) {
				op.userinfoMutate = func(u map[string]any) { u["sub"] = "user-2" }
			},
			nonce: "n", wantSub: "sub",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			op := newFakeOP(t, tc.mutate)
			err := runExchange(t, op, tc.nonce)
			if err == nil {
				t.Fatalf("期望失败但换票成功")
			}
			if !strings.Contains(err.Error(), tc.wantSub) {
				t.Fatalf("错误信息 %q 未包含 %q", err.Error(), tc.wantSub)
			}
		})
	}
}

func (op *fakeOP) mutateSignKeyDifferent(t *testing.T) {
	t.Helper()
	otherKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	op.mu.Lock()
	op.signKey = otherKey
	op.mu.Unlock()
}
