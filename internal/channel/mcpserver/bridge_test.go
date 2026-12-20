package mcpserver

import (
	"net/http"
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
