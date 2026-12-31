// service_webhook_inbound_cap_test.go —— 入站留痕字节/请求头上限回归。
package service

import (
	"context"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/oekit/logx"

	"github.com/yi-nology/argus/internal/config"
	"github.com/yi-nology/argus/internal/storage"
)

func TestTruncateBytesUTF8(t *testing.T) {
	src := strings.Repeat("中", 100) // 300 bytes
	for _, max := range []int{1, 5, 20, 100, 299} {
		got := truncateBytesUTF8(src, max)
		if len(got) > max || !utf8.ValidString(got) {
			t.Fatalf("max=%d len=%d valid=%v out=%q", max, len(got), utf8.ValidString(got), got)
		}
	}
	if got := truncateBytesUTF8("abc", 10); got != "abc" {
		t.Fatalf("未超限不应改动: %q", got)
	}
}

func TestEncodeInboundHeadersCapped(t *testing.T) {
	h := http.Header{}
	h.Set("Authorization", "Bearer super-secret")
	h.Set("X-Big", strings.Repeat("a", 100*1024))
	for i := range 200 {
		h.Set("X-Extra-"+string(rune('A'+i%26))+string(rune('0'+i/26)), strings.Repeat("v", 1024))
	}
	js := encodeInboundHeaders(h)
	if len(js) > inboundHeadersCap {
		t.Fatalf("headers_json 超上限: %d > %d", len(js), inboundHeadersCap)
	}
	if strings.Contains(js, "super-secret") {
		t.Fatal("凭证头不得落库")
	}
	if got := decodeInboundHeaders(js); len(got) == 0 {
		t.Fatal("裁剪后应为合法可解码 JSON")
	}
}

func TestRecordInboundPayloadByteCap(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "inbound-cap.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	svc := &Service{Store: st, Cfg: &config.Config{WebhookMaxBody: 200}, Log: logx.Nop()}
	payload := strings.Repeat("汉", 1000) // 3000 bytes
	id := svc.recordInbound(context.Background(), "gitea", "ev-cap", "pull_request", payload, "", true, "", "accepted", "", "")
	if id == "" {
		t.Fatal("recordInbound 应返回行 ID")
	}
	row, err := st.GetWebhookInboundPayload(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if len(row.Payload) > 200 || !utf8.ValidString(row.Payload) {
		t.Fatalf("payload 字节上限/UTF-8 破坏: len=%d valid=%v", len(row.Payload), utf8.ValidString(row.Payload))
	}
}

// TestEncodeInboundHeadersKeepsSignatureAfterOversizedKey 字典序靠前的大头
// 放不下时只跳过该头，不能放弃后续头（keep X-Hub-Signature-256 供重放复验）。
func TestEncodeInboundHeadersKeepsSignatureAfterOversizedKey(t *testing.T) {
	h := http.Header{}
	// 填充足够多大头把预算顶满（每值 1024，上限 64KiB）。
	for i := range 80 {
		k := fmt.Sprintf("X-Fill-%03d", i)
		h.Set(k, strings.Repeat("v", 1024))
	}
	// 字典序在签名头之前的极大头：截到单值上限 8KiB 后仍可能放不下。
	h.Set("X-Zz-Big", strings.Repeat("b", 200*1024))
	// 签名头字典序靠后且很小：continue 策略应保留它。
	h.Set("X-Hub-Signature-256", "sha256=deadbeef")
	js := encodeInboundHeaders(h)
	if len(js) > inboundHeadersCap {
		t.Fatalf("headers_json 超上限: %d > %d", len(js), inboundHeadersCap)
	}
	got := decodeInboundHeaders(js)
	if got.Get("X-Hub-Signature-256") != "sha256=deadbeef" {
		t.Fatalf("裁剪后应保留签名头，got=%q (keys=%d)", got.Get("X-Hub-Signature-256"), len(got))
	}
}

// TestEncodeInboundHeadersRedactsStaticTokens 静态令牌型平台签名头（值是配置
// secret 本身）不得落库，读面兜底脱敏能剔除历史遗留；重放按当前配置重新注入。
func TestEncodeInboundHeadersRedactsStaticTokens(t *testing.T) {
	h := http.Header{}
	h.Set("X-Gitlab-Token", "gl-secret-value")
	h.Set("X-Gitee-Token", "gitee-secret-value")
	h.Set("X-GitCode-Token", "gitcode-secret-value")
	h.Set("X-Gitlab-Event", "Merge Request Hook")
	js := encodeInboundHeaders(h)
	for _, secret := range []string{"gl-secret-value", "gitee-secret-value", "gitcode-secret-value"} {
		if strings.Contains(js, secret) {
			t.Fatalf("静态令牌头明文落库: %s", js)
		}
	}
	got := decodeInboundHeaders(js)
	if got.Get("X-Gitlab-Event") != "Merge Request Hook" {
		t.Fatalf("普通头应保留: %+v", got)
	}
	if got.Get("X-Gitlab-Token") != "" {
		t.Fatalf("令牌头应被剔除: %q", got.Get("X-Gitlab-Token"))
	}
	legacy := `{"X-Gitlab-Token":["old-secret"],"X-Gitlab-Event":["Push Hook"]}`
	if out := redactInboundHeadersJSON(legacy); strings.Contains(out, "old-secret") || !strings.Contains(out, "Push Hook") {
		t.Fatalf("历史行读面脱敏失败: %s", out)
	}

	svc := &Service{Cfg: &config.Config{Platforms: map[string]config.PlatformConfig{
		"gitlab": {BaseURL: "http://gitlab.test", Token: "tok", Secret: "gl-secret-value"},
	}}}
	replay := http.Header{}
	injectReplayWebhookSecret(svc, "gitlab", "default", replay)
	if replay.Get("X-Gitlab-Token") != "gl-secret-value" {
		t.Fatalf("重放应注入当前配置密钥: %q", replay.Get("X-Gitlab-Token"))
	}
	// 已有头不覆盖
	h2 := http.Header{}
	h2.Set("X-Gitlab-Token", "keep")
	injectReplayWebhookSecret(svc, "gitlab", "default", h2)
	if h2.Get("X-Gitlab-Token") != "keep" {
		t.Fatalf("已有头不应被覆盖: %q", h2.Get("X-Gitlab-Token"))
	}
}
