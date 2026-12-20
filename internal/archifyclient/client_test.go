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
	if err := c.Healthz(context.Background()); err == nil {
		t.Fatal("nil Healthz should return error")
	}
	if _, err := c.Render(context.Background(), RenderRequest{}); err == nil {
		t.Fatal("nil Render should return error")
	}
	if _, err := c.Compare(context.Background(), CompareRequest{}); err == nil {
		t.Fatal("nil Compare should return error")
	}
}

func TestErrorBranchesAndLRUEviction(t *testing.T) {
	var failMode atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch failMode.Load() {
		case 1:
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte("busy"))
		case 2:
			w.WriteHeader(http.StatusOK)
			// empty body
		default:
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("<html>ok</html>"))
		}
	}))
	defer srv.Close()

	// trailing slash trimmed, timeout <= 0 defaults
	c := New(srv.URL+"///", -1)
	if c.baseURL != srv.URL {
		t.Fatalf("baseURL = %q, want %q", c.baseURL, srv.URL)
	}

	failMode.Store(1)
	if err := c.Healthz(context.Background()); err == nil {
		t.Fatal("Healthz 503 should error")
	}
	if _, err := c.Render(context.Background(), RenderRequest{Type: "architecture", IR: json.RawMessage(`{"a":1}`)}); err == nil {
		t.Fatal("Render 503 should error")
	}
	if _, err := c.Compare(context.Background(), CompareRequest{BaseIR: json.RawMessage(`{}`), HeadIR: json.RawMessage(`{}`)}); err == nil {
		t.Fatal("Compare 503 should error")
	}

	failMode.Store(2)
	if _, err := c.Render(context.Background(), RenderRequest{Type: "architecture", IR: json.RawMessage(`{"a":2}`)}); err == nil {
		t.Fatal("Render empty body should error")
	}

	// Invalid URL triggers NewRequestWithContext / Do error branch.
	bad := New("://bad-url", 0)
	if _, err := bad.Render(context.Background(), RenderRequest{Type: "architecture", IR: json.RawMessage(`{}`)}); err == nil {
		t.Fatal("invalid URL Render should error")
	}

	// LRU eviction & overwrite & oversize guard.
	c.put("k1", "v1")
	c.put("k1", "v1-updated") // overwrite existing
	if got, ok := c.get("k1"); !ok || got != "v1-updated" {
		t.Fatalf("overwrite get = (%q, %v)", got, ok)
	}
	c.put("oversize", string(make([]byte, maxCacheBytes+1)))
	if _, ok := c.get("oversize"); ok {
		t.Fatal("oversize value must not be cached")
	}
	for i := 0; i < maxCacheItems+5; i++ {
		k := string(rune('a'+(i%26))) + string(rune('0'+(i/26)))
		c.put(k, "val")
	}
	if c.lru.Len() > maxCacheItems {
		t.Fatalf("lru len %d > max %d", c.lru.Len(), maxCacheItems)
	}
	if _, ok := c.get("missing"); ok {
		t.Fatal("missing key must miss")
	}
}

func TestRenderOversizedResponseRejectedNotCached(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Length", "13000000") // > 12 MiB
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	c := New(srv.URL, 0)
	_, err := c.Render(context.Background(), RenderRequest{Type: "architecture", IR: json.RawMessage(`{"big":1}`)})
	if err == nil {
		t.Fatal("超限响应体应报错而非静默截断缓存")
	}
	if c.lru.Len() != 0 {
		t.Fatalf("超限响应不得写入缓存, lru len=%d", c.lru.Len())
	}
}
