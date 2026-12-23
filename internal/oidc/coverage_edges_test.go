package oidc

import (
	"context"
	"testing"
)

// TestIssuerAndRevokeTokenEdges Issuer 读取与 RevokeToken 边界：空白 token
// 直接成功、discovery 未声明 revocation_endpoint 时静默跳过（不阻断登出）。
func TestIssuerAndRevokeTokenEdges(t *testing.T) {
	op := newFakeOP(t, nil)
	cli := op.client(t)
	if got := cli.Issuer(); got != op.issuer {
		t.Fatalf("Issuer() = %q, want %q", got, op.issuer)
	}
	ctx := context.Background()
	if err := cli.RevokeToken(ctx, "   ", "refresh_token"); err != nil {
		t.Fatalf("空白 token 应静默成功: %v", err)
	}
	if err := cli.RevokeToken(ctx, "refresh-1", "refresh_token"); err != nil {
		t.Fatalf("无 revocation_endpoint 应静默跳过: %v", err)
	}
}
