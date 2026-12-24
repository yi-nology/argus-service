package mcpserver

import (
	"net/http"
	"strings"
	"testing"

	"github.com/cloudwego/hertz/pkg/app"
)

func TestBridgeWriterFlushesHeadersOnWriteHeader(t *testing.T) {
	c := app.NewContext(0)

	w := &bridgeWriter{c: c, header: http.Header{}}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Mcp-Session-Id", "sess-123")
	w.WriteHeader(http.StatusOK)

	if got := string(c.Response.Header.Get("Content-Type")); got != "text/event-stream" {
		t.Fatalf("Content-Type header 未在 WriteHeader 阶段写入: got %q", got)
	}
	if got := string(c.Response.Header.Get("Mcp-Session-Id")); got != "sess-123" {
		t.Fatalf("Mcp-Session-Id header 未在 WriteHeader 阶段写入: got %q", got)
	}
}

func TestBridgeWriterFlushHeadersWithoutWriteHeader(t *testing.T) {
	c := app.NewContext(0)

	w := &bridgeWriter{c: c, header: http.Header{}}
	w.Header().Set("Mcp-Session-Id", "sess-empty")
	if !w.wroteHeader {
		w.flushHeaders()
	}
	if got := string(c.Response.Header.Get("Mcp-Session-Id")); got != "sess-empty" {
		t.Fatalf("未显式调用 WriteHeader 时头部未回写: got %q", got)
	}
}

// TestBridgeWriterPreservesMultiValueHeaders 多值响应头桥接（#328）：内层
// Add 多个值（Set-Cookie / 普通多值头）不得被 Set 语义覆盖成最后一个。
func TestBridgeWriterPreservesMultiValueHeaders(t *testing.T) {
	c := app.NewContext(0)
	w := &bridgeWriter{c: c, header: http.Header{}}
	w.Header().Add("Set-Cookie", "a=1; Path=/")
	w.Header().Add("Set-Cookie", "b=2; Path=/")
	w.Header().Add("X-Multi", "one")
	w.Header().Add("X-Multi", "two")
	w.WriteHeader(http.StatusOK)

	got := c.Response.Header.PeekAll("X-Multi")
	if len(got) != 2 || string(got[0]) != "one" || string(got[1]) != "two" {
		t.Fatalf("普通多值头被覆盖: %q", got)
	}
	var cookies []string
	c.Response.Header.VisitAllCookie(func(_, v []byte) {
		cookies = append(cookies, string(v))
	})
	if len(cookies) != 2 || !strings.Contains(cookies[0], "a=1") || !strings.Contains(cookies[1], "b=2") {
		t.Fatalf("多 Set-Cookie 被覆盖: %q", cookies)
	}
}
