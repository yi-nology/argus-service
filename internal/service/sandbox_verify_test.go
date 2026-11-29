package service

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	kernelbackend "github.com/yi-nology/goagent-kernel/backend"

	"github.com/yi-nology/argus/internal/osbsandbox"
)

func TestExtractGoTestFiles(t *testing.T) {
	gen := "### internal/x/a_test.go\n\n```go\npackage x\n\nimport \"testing\"\n\nfunc TestA(t *testing.T) {}\n```\n\n### b.go\n\n```go\npackage x\n```\n\n### internal/x/a_test.go\n\n```go\npackage dup\n```\n"
	files := extractGoTestFiles(gen)
	if len(files) != 1 {
		t.Fatalf("应只收 _test.go 且去重: %v", files)
	}
	code, ok := files["internal/x/a_test.go"]
	if !ok || !strings.Contains(code, "TestA") {
		t.Fatalf("提取错误: %q", code)
	}
	// 非法路径拒收
	if files := extractGoTestFiles("### ../evil_test.go\n\n```go\nx\n```"); len(files) != 0 {
		t.Fatalf("路径穿越应拒收: %v", files)
	}
	// 非法路径拒收
	if files := extractGoTestFiles("### /abs/x_test.go\n\n```go\nx\n```"); len(files) != 0 {
		t.Fatalf("绝对路径应拒收: %v", files)
	}
}

func TestSanitizeTestPath(t *testing.T) {
	cases := map[string]string{
		"internal/x/a_test.go":   "internal/x/a_test.go",
		"`internal/x/a_test.go`": "internal/x/a_test.go",
		"- internal/x/a_test.go": "internal/x/a_test.go",
		"../evil_test.go":        "",
		"/abs_test.go":           "",
		"a.go":                   "",
		"":                       "",
	}
	for in, want := range cases {
		if got := sanitizeTestPath(in); got != want {
			t.Fatalf("sanitize(%q)=%q want %q", in, got, want)
		}
	}
}

// 包装命令真跑：fake 命令检查写入的测试文件存在（go build 语义的替身）。
func TestVerifyGenerated(t *testing.T) {
	dir := t.TempDir()
	mustWriteFile(t, filepath.Join(dir, "go.mod"), "module app\n\ngo 1.22\n")
	cfg := VerifyConfig{Cmd: `test -f {dir}/internal/x/a_test.go && echo found`, Timeout: 10 * time.Second}
	results := VerifyGenerated(context.Background(), cfg, dir,
		map[string]string{"internal/x/a_test.go": "package x\n"})
	if len(results) != 1 || !results[0].OK {
		t.Fatalf("results = %+v", results)
	}
	// 失败路径：包装命令报错 → 文件被清理（工作副本不留 argus 产物）。
	// 用独立文件名（success 用例已写入 a_test.go，同名会走 skip 分支）。
	cfgFail := VerifyConfig{Cmd: `exit 1`, Timeout: 10 * time.Second}
	results = VerifyGenerated(context.Background(), cfgFail, dir,
		map[string]string{"internal/x/b_test.go": "package x\n"})
	if len(results) != 1 || results[0].OK {
		t.Fatalf("失败应标记: %+v", results)
	}
	if _, err := os.Stat(filepath.Join(dir, "internal/x/b_test.go")); !os.IsNotExist(err) {
		t.Fatal("失败后写入的测试文件应被清理")
	}
	// 已存在同名文件：跳过不覆盖
	existing := filepath.Join(dir, "internal/x/y_test.go")
	mustWriteFile(t, existing, "package x // user code")
	results = VerifyGenerated(context.Background(), cfg, dir,
		map[string]string{"internal/x/y_test.go": "package x // generated"})
	if results[0].Skipped == "" || results[0].OK {
		t.Fatalf("已存在应跳过: %+v", results)
	}
	if strings.Contains(mustReadFile(t, existing), "generated") {
		t.Fatal("用户文件不得被覆盖")
	}
}

func TestRenderVerifySection(t *testing.T) {
	ok := renderVerifySection(context.Background(), []VerifyResult{{Path: "a_test.go", OK: true}})
	if !strings.Contains(ok, "全部通过") || !strings.Contains(ok, "a_test.go") {
		t.Fatalf("全过段错误: %q", ok)
	}
	fail := renderVerifySection(context.Background(), []VerifyResult{{Path: "a_test.go", OK: false, Output: "boom"}})
	if !strings.Contains(fail, "验证失败") || !strings.Contains(fail, "boom") {
		t.Fatalf("失败段错误: %q", fail)
	}
	skip := renderVerifySection(context.Background(), []VerifyResult{{Path: "a_test.go", Skipped: "已存在"}})
	if !strings.Contains(skip, "已存在") {
		t.Fatalf("跳过段错误: %q", skip)
	}
}

func mustWriteFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func mustReadFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestRunVerifyCmdOSB OpenSandbox 档：同路径挂载 + fail-closed（服务不可达不回退本地）。
func TestRunVerifyCmdOSB(t *testing.T) {
	var mu sync.Mutex
	var gotMount string
	var gotArgv []string
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/sandboxes":
			var body struct {
				Volumes []struct {
					Host struct {
						Path string `json:"path"`
					} `json:"host"`
				} `json:"volumes"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			if len(body.Volumes) > 0 {
				gotMount = body.Volumes[0].Host.Path
			}
			mu.Unlock()
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte(`{"id":"sb-1","status":{"state":"Running"}}`))
		case r.URL.Path == "/v1/sandboxes/sb-1/endpoints/44772":
			_, _ = w.Write([]byte(`{"endpoint":"` + srv.URL + `"}`))
		case r.URL.Path == "/ping":
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPost && r.URL.Path == "/command":
			var body struct {
				Argv []string `json:"argv"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			gotArgv = body.Argv
			mu.Unlock()
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte(`{"type":"stdout","text":"sandbox-ok\n"}` + "\n\n" +
				`{"type":"execution_complete","exit_code":0}` + "\n\n"))
		case r.Method == http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodGet && r.URL.Path == "/v1/sandboxes":
			_, _ = w.Write([]byte(`{"items":[],"pagination":{}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)

	dir := t.TempDir()
	osbsandbox.Configure(osbsandbox.Settings{
		Endpoint:    srv.URL,
		Isolation:   kernelbackend.IsolationContainer,
		VerifyImage: "verify:latest",
		Mounts:      osbsandbox.MountPolicy{AllowedSources: []string{dir}, AllowWritable: true},
	}, nil)
	t.Cleanup(func() { osbsandbox.Configure(osbsandbox.Settings{}, nil) })

	ok, out := runVerifyCmd(context.Background(), VerifyConfig{Cmd: `echo hi`, Timeout: 10 * time.Second}, dir)
	if !ok || !strings.Contains(out, "sandbox-ok") {
		t.Fatalf("沙箱路径应成功：%v / %q", ok, out)
	}
	mu.Lock()
	if len(gotArgv) != 3 || gotArgv[0] != "sh" || gotArgv[2] != "echo hi" {
		t.Fatalf("argv 映射不符：%v", gotArgv)
	}
	if gotMount != dir {
		t.Fatalf("同路径挂载不符：%q != %q", gotMount, dir)
	}
	mu.Unlock() // 提前解琐：下面的 fail-closed 面不碰记录

	// fail-closed：服务不可达 ⇒ false，绝不静默回退本地跑（声明与执行不许脱节）。
	osbsandbox.Configure(osbsandbox.Settings{
		Endpoint:    "http://127.0.0.1:1", // 必拒
		Isolation:   kernelbackend.IsolationContainer,
		VerifyImage: "verify:latest",
	}, nil)
	ok, out = runVerifyCmd(context.Background(), VerifyConfig{Cmd: `echo local-fallback`, Timeout: 5 * time.Second}, dir)
	if ok || strings.Contains(out, "local-fallback") {
		t.Fatalf("服务不可达必须 fail-closed，不许回退本地：%v / %q", ok, out)
	}
}

// TestRunVerifyCmdOSBReal 真服务验收（GAK_OSB_E2E_* 门控，缺省显式 skip）：
// 验证路径的 volumes 同路径挂载是 fake 证不了的线上形态，以真服务为准。
func TestRunVerifyCmdOSBReal(t *testing.T) {
	endpoint := os.Getenv("GAK_OSB_E2E_ENDPOINT")
	if endpoint == "" {
		t.Skip("未设 GAK_OSB_E2E_ENDPOINT：真服务验收需要 OpenSandbox 服务端")
	}
	dir := t.TempDir()
	mustWriteFile(t, filepath.Join(dir, "marker.txt"), "ok\n")
	osbsandbox.Configure(osbsandbox.Settings{
		Endpoint:    endpoint,
		APIKey:      os.Getenv("GAK_OSB_E2E_API_KEY"),
		Isolation:   kernelbackend.IsolationContainer,
		VerifyImage: "alpine:3.20",
		Mounts:      osbsandbox.MountPolicy{AllowedSources: []string{dir}, AllowWritable: true},
	}, nil)
	t.Cleanup(func() { osbsandbox.Configure(osbsandbox.Settings{}, nil) })

	ok, out := runVerifyCmd(context.Background(),
		VerifyConfig{Cmd: `test -f {dir}/marker.txt && echo verified`, Timeout: 2 * time.Minute}, dir)
	if !ok || !strings.Contains(out, "verified") {
		t.Fatalf("真服务验证路径失败：%v / %q", ok, out)
	}
}
