// pprof_test.go —— 按需 pprof 端点：开关、鉴权、采样可读（D1）。

package obs

import (
	"context"

	"fmt"
	"github.com/oekit/logx"
	"net"
	"net/http"
	"testing"
	"time"
)

// TestStartPprofDisabled 未配置地址 = 完全不起监听（默认关闭，零攻击面），
// shutdown 是 no-op 且可安全调用。
func TestStartPprofDisabled(t *testing.T) {
	shutdown, err := StartPprof(nil, PprofConfig{Addr: ""})
	if err != nil {
		t.Fatalf("空地址不应报错，got %v", err)
	}
	if shutdown == nil {
		t.Fatal("空地址应返回 no-op shutdown（供统一资源登记）")
	}
	if err := shutdown(context.Background()); err != nil {
		t.Fatalf("no-op shutdown 应无错，got %v", err)
	}
}

// TestStartPprofAuthAndServe 独立监听 + Bearer 鉴权：无 token 401、有 token 200
// 且能读到 pprof 索引。业务卡死时诊断面必须独活，所以走真实 TCP。
func TestStartPprofAuthAndServe(t *testing.T) {
	// 抢一个空闲端口再交回去给 ListenAndServe（同一端口，竞态窗口极小）。
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()

	shutdown, err := StartPprof(testLogger(), PprofConfig{Addr: addr, Token: "sekret"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = shutdown(context.Background()) }()

	// 等监听起来（StartRetryLoop 异步 ListenAndServe）
	deadline := time.Now().Add(3 * time.Second)
	var resp *http.Response
	for time.Now().Before(deadline) {
		resp, err = http.Get("http://" + addr + "/debug/pprof/")
		if err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err != nil {
		t.Fatalf("pprof 未在 3s 内就绪: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	// 无 token → 401
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("无 token 应 401，got %d", resp.StatusCode)
	}

	// 带 token → 200 且是 pprof 索引
	req, _ := http.NewRequest(http.MethodGet, "http://"+addr+"/debug/pprof/", nil)
	req.Header.Set("Authorization", "Bearer sekret")
	resp2, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp2.Body.Close() }()
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("带 token 应 200，got %d", resp2.StatusCode)
	}
	buf := make([]byte, 64)
	n, _ := resp2.Body.Read(buf)
	if n == 0 {
		t.Fatal("pprof 索引应有内容")
	}
}

// TestStartPprofNoAuth 未配 token 时无需鉴权（部署侧按暴露面自行加严）。
func TestStartPprofNoAuth(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	shutdown, err := StartPprof(testLogger(), PprofConfig{Addr: addr})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = shutdown(context.Background()) }()

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		resp, err := http.Get("http://" + addr + "/debug/pprof/goroutine?debug=1")
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("无 token 配置时应 200，got %d", resp.StatusCode)
			}
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal(fmt.Sprintf("pprof 未就绪"))
}

// testLogger 给 pprof 测试一个真 logger（nil 会被 GoSafe 吞掉导致监听不启）。
func testLogger() logx.Logger { return logx.NewSlogLogger("pprof-test") }
