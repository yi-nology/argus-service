// executor_test.go —— pkgprocx.Executor 沙箱实现的判据：镜像映射、请求映射、
// OnLine 补发语义、错误哨兵与截断事实。
package osbsandbox

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	pkgprocx "github.com/oekit/pkg/procx"

	kernelbackend "github.com/yi-nology/goagent-kernel/backend"
)

// newFakeExecutor 起假服务并从 Settings 构造执行器（与生产同一条构造线）。
func newFakeExecutor(t *testing.T, f *fakeOSB, s Settings) *Executor {
	t.Helper()
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.handler(srv.URL).ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	s.Endpoint = srv.URL
	if s.Isolation == kernelbackend.Isolation(0) {
		s.Isolation = kernelbackend.IsolationContainer
	}
	return s.NewExecutor()
}

// TestExecutorGolden 金线：镜像按 argv[0] 基名映射、同路径挂载、OnLine 逐行补发。
func TestExecutorGolden(t *testing.T) {
	dir := t.TempDir()
	f := &fakeOSB{sseDefault: sseOK("line1\nline2\n", "")}
	ex := newFakeExecutor(t, f, Settings{
		AgentImage:  "agent:default",
		AgentImages: map[string]string{"claude": "agent/claude:1"},
		Mounts:      MountPolicy{AllowedSources: []string{dir}, AllowWritable: true},
	})
	var lines []string
	got, err := ex.Exec(context.Background(), pkgprocx.RunRequest{
		Argv:    []string{"claude", "-p", "review"},
		Dir:     dir,
		Env:     []string{"A=1"},
		Timeout: 30 * time.Second,
		OnLine:  func(l string) { lines = append(lines, l) },
	})
	if err != nil || got.ExitCode != 0 {
		t.Fatalf("金线应成功：%+v / %v", got, err)
	}
	if got.Stdout != "line1\nline2\n" {
		t.Fatalf("stdout 不符：%q", got.Stdout)
	}
	if len(lines) != 2 || lines[0] != "line1" || lines[1] != "line2" {
		t.Fatalf("OnLine 逐行补发不符（不带换行/不丢行）：%v", lines)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	cb := f.createBodies[0]
	if cb.Image.URI != "agent/claude:1" {
		t.Fatalf("镜像映射（argv[0] 基名）不符：%q", cb.Image.URI)
	}
	if len(f.commandArgvs) != 1 || f.commandArgvs[0][0] != "claude" {
		t.Fatalf("argv 应原样进沙箱：%v", f.commandArgvs)
	}
	if len(cb.Volumes) != 1 || cb.Volumes[0].Host.Path != dir || cb.Volumes[0].MountPath != dir {
		t.Fatalf("同路径挂载不符：%+v", cb.Volumes)
	}
	if f.commandEnvs[0]["A"] != "1" {
		t.Fatalf("Env 实值应透传：%v", f.commandEnvs[0])
	}
}

// TestExecutorImageFallback 无映射落缺省镜像。
func TestExecutorImageFallback(t *testing.T) {
	f := &fakeOSB{sseDefault: sseOK("", "")}
	ex := newFakeExecutor(t, f, Settings{AgentImage: "agent:default"})
	_, err := ex.Exec(context.Background(), pkgprocx.RunRequest{Argv: []string{"unknown-cli"}})
	if err != nil {
		t.Fatalf("Exec 失败：%v", err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.createBodies[0].Image.URI != "agent:default" {
		t.Fatalf("应落缺省镜像：%q", f.createBodies[0].Image.URI)
	}
}

// TestExecutorErrorSentinels 契约哨兵：非零退出带尾巴、墙钟到点 ErrTimeout、
// 空 argv 响亮拒绝。
func TestExecutorErrorSentinels(t *testing.T) {
	t.Run("非零退出：error + ExitCode + stderr 尾巴", func(t *testing.T) {
		f := &fakeOSB{sseDefault: sseFail(3, "CommandExecError", "boom")}
		ex := newFakeExecutor(t, f, Settings{AgentImage: "a:1"})
		got, err := ex.Exec(context.Background(), pkgprocx.RunRequest{Argv: []string{"x"}})
		if err == nil || got.ExitCode != 3 {
			t.Fatalf("非零退出应 error+ExitCode：%+v / %v", got, err)
		}
		if !strings.Contains(err.Error(), "boom") {
			t.Fatalf("error 应含 stderr 尾巴：%v", err)
		}
	})
	t.Run("墙钟到点：ErrTimeout", func(t *testing.T) {
		f := &fakeOSB{sseDefault: sseFail(-1, "CommandTimeout", "deadline")}
		ex := newFakeExecutor(t, f, Settings{AgentImage: "a:1"})
		_, err := ex.Exec(context.Background(), pkgprocx.RunRequest{
			Argv: []string{"x"}, Timeout: time.Second,
		})
		if err == nil || !strings.Contains(err.Error(), "执行超时") {
			t.Fatalf("期望 ErrTimeout 语义：%v", err)
		}
	})
	t.Run("空 argv 响亮拒绝", func(t *testing.T) {
		ex := newFakeExecutor(t, &fakeOSB{}, Settings{AgentImage: "a:1"})
		if _, err := ex.Exec(context.Background(), pkgprocx.RunRequest{}); err == nil {
			t.Fatal("空 argv 必须拒绝")
		}
	})
}

// TestExecutorTruncationAndPanic 截断事实布尔化；OnLine panic 熔断（lineWriter 同款）。
func TestExecutorTruncationAndPanic(t *testing.T) {
	t.Run("MaxStdout 裁剪 + Truncated 布尔", func(t *testing.T) {
		f := &fakeOSB{sseDefault: sseOK(strings.Repeat("a", 100), "")}
		ex := newFakeExecutor(t, f, Settings{AgentImage: "a:1"})
		got, err := ex.Exec(context.Background(), pkgprocx.RunRequest{
			Argv: []string{"x"}, MaxStdout: 10,
		})
		if err != nil {
			t.Fatalf("Exec 失败：%v", err)
		}
		if !got.StdoutTruncated || len(got.Stdout) == 0 || len(got.Stdout) > 10+3 {
			t.Fatalf("截断事实不符：%+v", got)
		}
	})
	t.Run("OnLine panic 后熔断不再回调", func(t *testing.T) {
		f := &fakeOSB{sseDefault: sseOK("a\nb\nc\n", "")}
		ex := newFakeExecutor(t, f, Settings{AgentImage: "a:1"})
		calls := 0
		_, err := ex.Exec(context.Background(), pkgprocx.RunRequest{
			Argv: []string{"x"},
			OnLine: func(string) {
				calls++
				panic("cb broken")
			},
		})
		if err != nil {
			t.Fatalf("回调 panic 不该上炸：%v", err)
		}
		if calls != 1 {
			t.Fatalf("panic 后应熔断（只回调一次）：%d", calls)
		}
	})
}
