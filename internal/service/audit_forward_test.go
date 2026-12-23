package service

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/oekit/logx"
)

// captureLogger 捕获 Warn 调用（audit 外送断言用）。
type captureLogger struct {
	logx.Logger
	mu    sync.Mutex
	warns []string
}

func (c *captureLogger) Warn(msg string, kv ...any) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.warns = append(c.warns, msg)
}

func (c *captureLogger) warnCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.warns)
}

// TestAuditForwarderEmptyBodyOK 端点返回 200 空响应体（215 实测形态）：
// 不产生 forward_failed 告警——v3.164.0 httpjson 误收编的假失败回归钉。
func TestAuditForwarderEmptyBodyOK(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK) // 200 + 空响应体
	}))
	defer srv.Close()

	lg := &captureLogger{}
	f := NewAuditForwarder(srv.URL, "", lg)
	f.send("k", "v")
	// worker 是后台 goroutine：轮询等消费完成（队列深度 1，5s 足够）
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && f.drops.Load() == 0 && len(f.ch) > 0 {
		time.Sleep(20 * time.Millisecond)
	}
	time.Sleep(200 * time.Millisecond)
	if n := lg.warnCount(); n != 0 {
		t.Fatalf("200 空响应体不应告警，got %d 条 WARN", n)
	}
}

// TestAuditForwarderStatusNon2xxWarns 非 2xx（5xx）必须告警——v3.164 修复的
// 原始缺陷（旧版 5xx 静默丢事件）回归钉。
func TestAuditForwarderStatusNon2xxWarns(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "siem unavailable", http.StatusBadGateway)
	}))
	defer srv.Close()

	lg := &captureLogger{}
	f := NewAuditForwarder(srv.URL, "", lg)
	f.send("k", "v")
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && len(f.ch) > 0 {
		time.Sleep(20 * time.Millisecond)
	}
	time.Sleep(200 * time.Millisecond)
	if n := lg.warnCount(); n == 0 {
		t.Fatal("502 应产生 forward_failed 告警")
	}
	// 告警须带 status 字段（可归因）
	lg.mu.Lock()
	defer lg.mu.Unlock()
	if len(lg.warns) == 0 || !strings.Contains(lg.warns[0], "forward_failed") {
		t.Fatalf("告警消息名不符：%v", lg.warns)
	}
}

// TestAuditForwarderTenantRouteOnly 仅租户路由形态（全局 URL 空）仍能外送；
// 未命中路由时明确告警后丢弃，不构造空 URL 请求。
func TestAuditForwarderTenantRouteOnly(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	lg := &captureLogger{}
	f := NewAuditForwarder("", "", lg)
	f.Routes = map[string]TenantRoute{"tenant-a": {URL: srv.URL}}
	f.send("tenant", "tenant-a", "k", "v")
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && hits.Load() == 0 {
		time.Sleep(20 * time.Millisecond)
	}
	if hits.Load() != 1 {
		t.Fatalf("租户路由应收到 1 次外送, got %d", hits.Load())
	}
	f.send("tenant", "other", "k", "v")
	for time.Now().Before(time.Now().Add(2*time.Second)) && len(f.ch) > 0 {
		time.Sleep(20 * time.Millisecond)
	}
	time.Sleep(150 * time.Millisecond)
	lg.mu.Lock()
	defer lg.mu.Unlock()
	found := false
	for _, w := range lg.warns {
		if strings.Contains(w, "forward_dropped_no_endpoint") {
			found = true
		}
	}
	if !found {
		t.Fatalf("无端点租户事件应记 forward_dropped_no_endpoint 告警: %v", lg.warns)
	}
}
