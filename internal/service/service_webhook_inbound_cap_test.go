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
