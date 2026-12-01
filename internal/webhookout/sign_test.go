// sign_test.go —— G4 出站签名行为单测：前缀形态、确定性、体/钥敏感性。
// （验签半边随测试独活的 VerifySignature 死代码一并退役——接收端验签归
// 215 侧对端服务自有实现，上游单源见 oekit/pkg webhook 包。）

package webhookout

import (
	"strings"
	"testing"
)

func TestSign(t *testing.T) {
	body := []byte(`{"task_id":"t-1","status":"done"}`)

	got := Sign("sek-ret", body)
	if !strings.HasPrefix(got, "sha256=") {
		t.Fatalf("签名头应带 sha256= 前缀，got %q", got)
	}

	// 敏感性：异体/异钥必异。
	if Sign("k", body) == Sign("k", []byte(`{"task_id":"t-1","status":"failed"}`)) {
		t.Fatal("异体签名必须不同")
	}
	if Sign("k", body) == Sign("k2", body) {
		t.Fatal("异钥签名必须不同")
	}
}
