// qa_tools_workcopy_test.go —— readQAWorkcopyFile 安全边界（v9.7.1 coverage
// 棘轮补课：e50052d 引入的 QA 工作副本直读此前 0% 覆盖）。

package qa

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cloudwego/eino/components/tool"
	"github.com/oagentkit/tools/workcopy"
	"github.com/oekit/logx"
)

func TestReadQAWorkcopyFileSafety(t *testing.T) {
	root := t.TempDir()
	inside := filepath.Join(root, "src", "a.go")
	if err := os.MkdirAll(filepath.Dir(inside), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(inside, []byte("package a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "dir"), 0o755); err != nil {
		t.Fatal(err)
	}
	// 符号链接逃逸：root/leak -> root 外的 secret。
	outside := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(outside, []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "leak")); err != nil {
		t.Fatal(err)
	}
	// 超过 4MiB 上限的普通文件（稀疏文件，避免真写 4MB）。
	big := filepath.Join(root, "big.bin")
	f, err := os.Create(big)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(qaWorkcopyFileMaxBytes + 1); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()

	cases := []struct {
		name    string
		root    string
		rel     string
		wantOK  bool
		wantTxt string
	}{
		{"空 root", "", "src/a.go", false, ""},
		{"空路径", root, "  ", false, ""},
		{"正常文件", root, "src/a.go", true, "package a\n"},
		{"带前导斜杠", root, "/src/a.go", true, "package a\n"},
		{"点路径", root, ".", false, ""},
		{"父目录穿越", root, "../secret.txt", false, ""},
		{"绝对路径", root, outside, false, ""},
		{"符号链接逃逸", root, "leak", false, ""},
		{"目录非普通文件", root, "dir", false, ""},
		{"超过大小上限", root, "big.bin", false, ""},
		{"不存在", root, "nope.txt", false, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := readQAWorkcopyFile(tc.root, tc.rel)
			if ok != tc.wantOK {
				t.Fatalf("ok=%v want %v (content=%q)", ok, tc.wantOK, got)
			}
			if ok && got != tc.wantTxt {
				t.Fatalf("content=%q want %q", got, tc.wantTxt)
			}
		})
	}
}

// TestDiffFileToolsWorkcopyBranches 覆盖 get_file 的本地优先/远端回退分支
// （e50052d 新增；v9.7.1 coverage 棘轮补课）。
func TestDiffFileToolsWorkcopyBranches(t *testing.T) {
	e, _, fp := newTestEngine(t, &fakeModel{})
	write := func(root, rel, content string) {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// peek 根只放 both.go；fallback.go 只在 ensure 根的"惰性就绪"副本里。
	peekRoot := t.TempDir()
	ensureRoot := t.TempDir()
	write(peekRoot, "both.go", "package local\n")
	write(ensureRoot, "fallback.go", "package fallback\n")
	fp.files["remote.go"] = "package remote\n"

	ensureCalls := 0
	peek := func() string { return peekRoot }
	ensure := func(context.Context) string { ensureCalls++; return ensureRoot }
	_, getFile, err := buildDiffFileToolsWithWC(e, context.Background(),
		"gitea", "acme", "app", "7", peek, ensure)
	if err != nil {
		t.Fatal(err)
	}

	// 工作副本命中：本地内容优先于远端。
	out := invokeTool(t, getFile, `{"path":"both.go"}`)
	if !strings.Contains(out, "1|package local") {
		t.Fatalf("本地优先未生效: %q", out)
	}
	// 本地未命中 → 远端。
	out = invokeTool(t, getFile, `{"path":"remote.go"}`)
	if !strings.Contains(out, "1|package remote") {
		t.Fatalf("本地未命中应回落远端: %q", out)
	}
	// 远端失败 → ensureWC 惰性就绪后本地自愈。
	out = invokeTool(t, getFile, `{"path":"fallback.go"}`)
	if !strings.Contains(out, "1|package fallback") {
		t.Fatalf("远端失败应本地自愈: %q", out)
	}
	if ensureCalls == 0 {
		t.Fatal("远端失败应触发 ensureWC")
	}
}

// TestBuildToolsWorkcopyClosures 覆盖 buildTools 里 peekWC/ensureWC 的
// 无工作副本与惰性解析失败分支（e50052d 新增；覆盖率棘轮补课）。
func TestBuildToolsWorkcopyClosures(t *testing.T) {
	e, _, _ := newTestEngine(t, &fakeModel{})
	ctx := context.Background()
	find := func(tools []tool.BaseTool, name string) tool.BaseTool {
		for _, tl := range tools {
			if info, err := tl.Info(ctx); err == nil && info.Name == name {
				return tl
			}
		}
		t.Fatalf("工具 %s 不存在", name)
		return nil
	}

	tools, _, err := e.tools(ctx, "gitea", "acme", "app", "7")
	if err != nil {
		t.Fatal(err)
	}
	getFile := find(tools, "get_file")
	// 无 WC：peek 空 → 远端失败 → ensureWC 因 WC nil 返回空 → 错误回注。
	out := invokeTool(t, getFile, `{"path":"absent.go"}`)
	if !strings.Contains(out, "error") {
		t.Fatalf("无工作副本应回注错误: %q", out)
	}

	// 挂上 WC + CodeSearch：search_code 首调触发 ensureWC，池无凭证解析失败→降级。
	e.WC = workcopy.NewPool(t.TempDir(), logx.Nop())
	e.CodeSearch = true
	tools, _, err = e.tools(ctx, "gitea", "acme", "app", "7")
	if err != nil {
		t.Fatal(err)
	}
	searchCode := find(tools, "search_code")
	out = invokeTool(t, searchCode, `{"pattern":"x"}`)
	if !strings.Contains(out, "工作副本不可用") {
		t.Fatalf("惰性解析失败应降级: %q", out)
	}
}
