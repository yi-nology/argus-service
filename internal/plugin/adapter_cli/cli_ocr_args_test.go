package adapter_cli

// cli_ocr_args_test.go —— OCR 参数/环境面测试（2026-12-14 从 cli_ocr_test.go
// 拆出：撞 400 行架构阈值）。

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/oekit/logx"

	"github.com/yi-nology/argus/internal/plugin"
)

// TestInvoke_OCRExcludeOverrideAndNoDup 上游 --exclude 接线（2026-12-14 最佳
// 实践对齐）：OCR_EXCLUDE 环境变量整体覆盖默认噪声清单；cmd 已显式声明
// --exclude 时不重复注入。脚本不写 --output 文件 → 顺带覆盖 stdout 回退路径。
func TestInvoke_OCRExcludeOverrideAndNoDup(t *testing.T) {
	t.Setenv("OCR_EXCLUDE", "tmp/**,docs/**")
	dir := t.TempDir()
	probePath := filepath.Join(dir, "probe.txt")
	ocrBin := filepath.Join(dir, "ocr")
	script := `#!/bin/sh
printf 'ARGS=%s\n' "$*" > "` + probePath + `"
printf '{"status":"success","comments":[]}'
`
	if err := os.WriteFile(ocrBin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	task := plugin.Task{PR: plugin.PRContext{
		Platform: "gitea", Owner: "o", Repo: "r", Number: "1",
		BaseBranch: "main", DefaultBranch: "main", HeadSHA: "abc",
	}}

	p := New(
		plugin.AgentManifest{Name: "ocr", Timeout: 30 * time.Second},
		[]string{ocrBin, "review", "--format", "json"},
		"full", nil, &fakePool{dir: dir}, logx.Nop(),
	)
	if _, err := p.Invoke(context.Background(), task); err != nil {
		t.Fatalf("Invoke: %v", err)
	}
	probe, err := os.ReadFile(probePath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(probe), "--exclude tmp/**,docs/**") {
		t.Fatalf("OCR_EXCLUDE 未生效: %s", probe)
	}
	if strings.Contains(string(probe), "node_modules") {
		t.Fatalf("环境覆盖后不应注入默认清单: %s", probe)
	}

	// cmd 已显式 --exclude → 不重复注入
	p2 := New(
		plugin.AgentManifest{Name: "ocr", Timeout: 30 * time.Second},
		[]string{ocrBin, "review", "--format", "json", "--exclude", "given/**"},
		"full", nil, &fakePool{dir: dir}, logx.Nop(),
	)
	if _, err := p2.Invoke(context.Background(), task); err != nil {
		t.Fatalf("Invoke2: %v", err)
	}
	probe2, err := os.ReadFile(probePath)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Count(string(probe2), "--exclude"); got != 1 {
		t.Fatalf("--exclude 应恰 1 次, got %d: %s", got, probe2)
	}
	if !strings.Contains(string(probe2), "--exclude given/**") {
		t.Fatalf("显式 exclude 被改写: %s", probe2)
	}
}

// TestInvoke_OCRMergeBasePreResolved 父侧 merge-base 预解析（2026-12-14 20
// 实弹：平台证书过期→deepen 失败→OCR 内部 merge-base exit1 整组失败）：
// 父侧能解出 merge-base 时传显式 SHA（--from <sha>），OCR 无需再算、不触网。
func TestInvoke_OCRMergeBasePreResolved(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("环境无 git")
	}
	dir := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-q")
	git("checkout", "-q", "-b", "main")
	git("-c", "user.email=t@t", "-c", "user.name=t", "commit", "-q", "--allow-empty", "-m", "base")
	base := git("rev-parse", "HEAD")
	git("update-ref", "refs/remotes/origin/main", base) // 模拟 origin/main 跟踪引用
	git("checkout", "-q", "-b", "feature")
	git("-c", "user.email=t@t", "-c", "user.name=t", "commit", "-q", "--allow-empty", "-m", "feat")

	probePath := filepath.Join(dir, "probe.txt")
	ocrBin := filepath.Join(dir, "ocr")
	script := `#!/bin/sh
printf 'ARGS=%s\n' "$*" > "` + probePath + `"
printf '{"status":"success","comments":[]}'
`
	if err := os.WriteFile(ocrBin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	p := New(
		plugin.AgentManifest{Name: "ocr", Timeout: 30 * time.Second},
		[]string{ocrBin, "review", "--format", "json"},
		"full", nil, &fakePool{dir: dir}, logx.Nop(),
	)
	task := plugin.Task{PR: plugin.PRContext{
		Platform: "gitea", Owner: "o", Repo: "r", Number: "1",
		BaseBranch: "main", DefaultBranch: "main", HeadSHA: base,
	}}
	if _, err := p.Invoke(context.Background(), task); err != nil {
		t.Fatalf("Invoke: %v", err)
	}
	probe, err := os.ReadFile(probePath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(probe), "--from "+base+" --to HEAD") {
		t.Fatalf("应传显式 merge-base SHA（%s）: %s", base, probe)
	}
	if strings.Contains(string(probe), "origin/main") {
		t.Fatalf("解析成功后不应再传分支名: %s", probe)
	}
}

// TestResolveCLIEnv_ExplicitOCREnvPassthrough 宿主显式 OCR_LLM_* 必须透传
// （2026-12-14 20 实弹：显式配置被 continue 吞掉 → OCR "no valid LLM endpoint"；
// 且显式值不得被 OPENAI_* 桥接覆盖）。
func TestResolveCLIEnv_ExplicitOCREnvPassthrough(t *testing.T) {
	t.Setenv("OCR_LLM_URL", "http://spark.internal:8000/v1")
	t.Setenv("OCR_LLM_TOKEN", "spark-noauth")
	t.Setenv("OCR_LLM_MODEL", "/models/q4")
	t.Setenv("OCR_LLM_PROTOCOL", "")
	t.Setenv("OCR_USE_ANTHROPIC", "")
	t.Setenv("OPENAI_BASE_URL", "http://openai-should-not-win/v1")
	t.Setenv("OPENAI_API_KEY", "sk-openai")
	t.Setenv("OPENAI_MODEL", "qwen-x")

	env := resolveCLIEnv(
		[]string{"OCR_LLM_URL", "OCR_LLM_TOKEN", "OCR_LLM_MODEL", "OCR_LLM_PROTOCOL"},
		[]string{"ocr", "review", "--format", "json"},
	)
	joined := strings.Join(env, "\n")
	for _, want := range []string{
		"OCR_LLM_URL=http://spark.internal:8000/v1",
		"OCR_LLM_TOKEN=spark-noauth",
		"OCR_LLM_MODEL=/models/q4",
		"OCR_LLM_PROTOCOL=openai",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("缺 %q；env=%v", want, env)
		}
	}
	if strings.Contains(joined, "openai-should-not-win") {
		t.Fatalf("显式配置被 OPENAI_* 桥接覆盖: %v", env)
	}
}
