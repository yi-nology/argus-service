package archifyclient

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestRenderCachingAndCompare(t *testing.T) {
	var renderCalls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/healthz":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"ok":true}`))
		case "/v1/render":
			atomic.AddInt32(&renderCalls, 1)
			var req RenderRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Fatal(err)
			}
			if req.Quality != "showcase" {
				t.Fatalf("expected default quality showcase, got %q", req.Quality)
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte("<!doctype html><html>rendered</html>"))
		case "/v1/compare":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte("<!doctype html><html>delta</html>"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	c := New(srv.URL, 0)
	if !c.Enabled() {
		t.Fatal("expected enabled client")
	}
	if err := c.Healthz(context.Background()); err != nil {
		t.Fatalf("Healthz: %v", err)
	}

	ir := json.RawMessage(`{"schema_version":1,"diagram_type":"architecture"}`)
	h1, err := c.Render(context.Background(), RenderRequest{Type: "architecture", IR: ir, Locale: "zh-CN"})
	if err != nil || h1 == "" {
		t.Fatalf("Render 1 failed: %q %v", h1, err)
	}
	h2, err := c.Render(context.Background(), RenderRequest{Type: "architecture", IR: ir, Locale: "zh-CN"})
	if err != nil || h2 != h1 {
		t.Fatalf("Render 2 cache mismatch: %q vs %q (%v)", h2, h1, err)
	}
	if got := atomic.LoadInt32(&renderCalls); got != 1 {
		t.Fatalf("expected 1 remote render call due to SHA-256 cache, got %d", got)
	}

	delta, err := c.Compare(context.Background(), CompareRequest{BaseIR: ir, HeadIR: ir})
	if err != nil || delta == "" {
		t.Fatalf("Compare failed: %q %v", delta, err)
	}
}

func TestNilClientDisabled(t *testing.T) {
	var c *Client
	if c.Enabled() {
		t.Fatal("nil client must not be enabled")
	}
	if New("", 0) != nil {
		t.Fatal("empty URL must return nil")
	}
}
