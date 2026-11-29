// sign_test.go —— G4 出站签名的行为单测：正确签名验过、改体/换钥/空钥必拒。

package webhookout

import (
	"strings"
	"testing"
)

func TestSign_VerifySignature(t *testing.T) {
	body := []byte(`{"task_id":"t-1","status":"done"}`)
	sig := Sign("sek-ret", body)
	if !strings.HasPrefix(sig, "sha256=") {
		t.Fatalf("签名头应带 sha256= 前缀，got %q", sig)
	}

	cases := []struct {
		name   string
		secret string
		body   []byte
		header string
		want   bool
	}{
		{"正确签名验过", "sek-ret", body, sig, true},
		{"裸 hex 形态（平台 wire 兼容）", "sek-ret", body, strings.TrimPrefix(sig, "sha256="), true},
		{"改体后必拒", "sek-ret", []byte(`{"task_id":"t-1","status":"failed"}`), sig, false},
		{"换钥后必拒", "other-key", body, sig, false},
		{"空密钥恒拒（没配≠放行）", "", body, Sign("", body), false},
		{"空签名头拒绝", "sek-ret", body, "", false},
		{"非 hex 签名拒绝", "sek-ret", body, "sha256=zzzz", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := VerifySignature(tc.secret, tc.body, tc.header); got != tc.want {
				t.Fatalf("VerifySignature = %v, want %v", got, tc.want)
			}
		})
	}
}
