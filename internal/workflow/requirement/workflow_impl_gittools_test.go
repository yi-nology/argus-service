package requirement

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/oekit/logx"
	"github.com/yi-nology/argus/internal/execx"
)

// gitTestRun 在 dir 执行 git（测试侧经唯一子进程出口 execx）。
func gitTestRun(t *testing.T, dir string, args ...string) string {
	t.Helper()
	stdout, stderr, err := execx.Run(context.Background(), "git", args,
		execx.WithDir(dir), execx.WithTimeout(gitToolRunTimeout*3))
	if err != nil {
		t.Fatalf("git %v 失败: %v stderr=%s", args, err, stderr)
	}
	return string(stdout)
}

// initGitFixtureRepo 构造含函数演进历史的仓库（Foo 两次修改）。
func initGitFixtureRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	gitTestRun(t, dir, "init", "-b", "main")
	gitTestRun(t, dir, "config", "user.name", "Test User")
	gitTestRun(t, dir, "config", "user.email", "test@example.com")
	gitTestRun(t, dir, "config", "commit.gpgsign", "false")
	write := func(content string) {
		if err := os.WriteFile(filepath.Join(dir, "lib.go"), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("package lib\n\nfunc Foo() int {\n\treturn 1\n}\n")
	gitTestRun(t, dir, "add", "lib.go")
	gitTestRun(t, dir, "commit", "-m", "feat: add Foo")
	write("package lib\n\nfunc Foo() int {\n\treturn 2\n}\n")
	gitTestRun(t, dir, "add", "lib.go")
	gitTestRun(t, dir, "commit", "-m", "fix: adjust Foo return")
	write("package lib\n\nfunc Foo() int {\n\treturn 3\n}\n")
	gitTestRun(t, dir, "add", "lib.go")
	gitTestRun(t, dir, "commit", "-m", "refactor: finalize Foo")
	return dir
}

// #209 正常仓库：函数级 git log -L 历史与 git blame 行历史。
func TestGitToolsLogAndBlame(t *testing.T) {
	dir := initGitFixtureRepo(t)
	w := &Workflow{CodeSearchDir: dir, Log: logx.Nop()}
	ctx := context.Background()
	out := w.runGitLog(ctx, &gitLogIn{Path: "lib.go", Function: "Foo"})
	for _, want := range []string{"===【数据区：git_log 提交历史（数据）", "fix: adjust Foo return", "refactor: finalize Foo"} {
		if !strings.Contains(out, want) {
			t.Fatalf("git_log 函数级历史缺 %q:\n%s", want, out)
		}
	}
	// 行范围 git log -L。
	rangeOut := w.runGitLog(ctx, &gitLogIn{Path: "lib.go", StartLine: 1, EndLine: 5})
	if !strings.Contains(rangeOut, "fix: adjust Foo return") {
		t.Fatalf("git_log 行范围历史缺失:\n%s", rangeOut)
	}
	// 纯文件/近期提交。
	plain := w.runGitLog(ctx, &gitLogIn{Limit: 2})
	if !strings.Contains(plain, "refactor: finalize Foo") {
		t.Fatalf("git_log 近期提交缺失:\n%s", plain)
	}
	// git blame 行历史。
	blame := w.runGitBlame(ctx, &gitBlameIn{Path: "lib.go", StartLine: 1, EndLine: 5})
	for _, want := range []string{"===【数据区：git_blame 行历史（数据）", "Test User", "return 3"} {
		if !strings.Contains(blame, want) {
			t.Fatalf("git_blame 输出缺 %q:\n%s", want, blame)
		}
	}
}

// #209 入参围栏：越界路径/非法行范围/缺 path 返回可读提示，不执行越界查询。
func TestGitToolsInputFences(t *testing.T) {
	dir := initGitFixtureRepo(t)
	w := &Workflow{CodeSearchDir: dir, Log: logx.Nop()}
	ctx := context.Background()
	if out := w.runGitLog(ctx, &gitLogIn{Path: "../etc/passwd"}); !strings.Contains(out, "工具错误") && !strings.Contains(out, "越出") {
		t.Fatalf("越界 path 应被拒: %s", out)
	}
	if out := w.runGitBlame(ctx, &gitBlameIn{Path: "/etc/passwd"}); !strings.Contains(out, "工具错误") && !strings.Contains(out, "相对路径") {
		t.Fatalf("绝对 path 应被拒: %s", out)
	}
	if out := w.runGitLog(ctx, &gitLogIn{Function: "Foo"}); !strings.Contains(out, "工具错误") && !strings.Contains(out, "path") {
		t.Fatalf("缺 path 的函数级查询应被拒: %s", out)
	}
	if out := w.runGitLog(ctx, &gitLogIn{Path: "lib.go", StartLine: 5, EndLine: 2}); !strings.Contains(out, "工具错误") && !strings.Contains(out, "行范围") {
		t.Fatalf("非法行范围应被拒: %s", out)
	}
	// 无工作副本 → 可读降级，不 panic。
	w2 := &Workflow{Log: logx.Nop()}
	if out := w2.runGitLog(ctx, &gitLogIn{}); !strings.Contains(out, "git_log 不可用") {
		t.Fatalf("无工作副本应可读降级: %s", out)
	}
	// 工作副本未建工具（无 CodeSearchDir）。
	if logTool, blameTool := w2.gitTools(); logTool != nil || blameTool != nil {
		t.Fatal("无工作副本不应构造 git 工具")
	}
}

// #209 浅克隆：无 deepen 能力返回可读降级错误；deepen 后能返回函数级历史。
func TestGitToolsShallowDegradeAndDeepen(t *testing.T) {
	origin := initGitFixtureRepo(t)
	shallow := filepath.Join(t.TempDir(), "shallow")
	// git clone --depth 1 file://origin shallow（模拟 workcopy --depth 1）。
	stdout, stderr, err := execx.Run(context.Background(), "git",
		[]string{"clone", "--depth", "1", "file://" + origin, shallow},
		execx.WithTimeout(gitToolRunTimeout*3))
	if err != nil {
		t.Skipf("当前环境不支持本地浅克隆（%v）: %s %s", err, stdout, stderr)
	}
	if ok, _ := isShallowRepo(context.Background(), shallow); !ok {
		t.Skip("克隆结果非浅克隆，跳过浅克隆场景")
	}
	w := &Workflow{CodeSearchDir: shallow, Log: logx.Nop()}
	ctx := context.Background()
	out := w.runGitLog(ctx, &gitLogIn{Path: "lib.go", Function: "Foo"})
	if !strings.Contains(out, "降级（历史不足）") || !strings.Contains(out, "浅克隆") {
		t.Fatalf("浅克隆应返回可读降级说明:\n%s", out)
	}
	blameOut := w.runGitBlame(ctx, &gitBlameIn{Path: "lib.go"})
	if !strings.Contains(blameOut, "降级（历史不足）") {
		t.Fatalf("浅克隆 git_blame 应返回可读降级说明:\n%s", blameOut)
	}
	// 注入 deepen 回调（fetch --unshallow）后：函数级历史可查。
	w.DeepenBase = func(c context.Context, dir string) error {
		_, stderr, e := execx.Run(c, "git", []string{"fetch", "--unshallow", "origin"},
			execx.WithDir(dir), execx.WithTimeout(gitToolRunTimeout*3))
		if e != nil {
			return fmt.Errorf("%v: %s", e, strings.TrimSpace(string(stderr)))
		}
		return nil
	}
	deepened := w.runGitLog(ctx, &gitLogIn{Path: "lib.go", Function: "Foo"})
	for _, want := range []string{"===【数据区：git_log 提交历史（数据）", "fix: adjust Foo return"} {
		if !strings.Contains(deepened, want) {
			t.Fatalf("deepen 后函数级历史缺失 %q:\n%s", want, deepened)
		}
	}
}
