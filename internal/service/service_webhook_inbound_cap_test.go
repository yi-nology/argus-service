// service_webhook_inbound_cap_test.go —— 入站留痕字节/请求头上限回归。
package service

import (
	"context"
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
