package adapter_cli

// cli_ocr_inject_test.go —— B1 指令接缝（--background-file）与 B2 规则专岗
// （--effort/--rule）注入面测试。

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/oekit/logx"

	"github.com/yi-nology/argus/internal/plugin"
)

// injectProbeScript 记录 argv 并把 --background-file/--rule 指向的文件拷出
// 供断言（内容面验证：指令/规则集真的落进文件）。
const injectProbeScript = `#!/bin/sh
probe="%s"
rulecopy="%s"
printf 'ARGS=%%s\n' "$*" > "$probe"
prev=""
for a in "$@"; do
  if [ "$prev" = "--rule" ]; then cp "$a" "$rulecopy"; fi
  prev="$a"
done
printf '{"status":"success","comments":[]}'
`

func writeInjectProbe(t *testing.T, dir string) string {
	t.Helper()
	script := fmt.Sprintf(injectProbeScript,
		filepath.Join(dir, "probe.txt"), filepath.Join(dir, "rulecopy.json"))
	ocrBin := filepath.Join(dir, "ocr")
	if err := os.WriteFile(ocrBin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return ocrBin
}

func injectTask() plugin.Task {
	task := plugin.Task{PR: plugin.PRContext{
		Platform: "gitea", Owner: "o", Repo: "r", Number: "1",
		Title: "修复登录超时", BaseBranch: "main", DefaultBranch: "main", HeadSHA: "abc",
	}}
	task.Artifacts = map[string]string{}
	return task
}

// B1：专岗指令/仓库指引非空 → --background-file（内容含指令与围栏）；
// 全空 → 旧 --background <title> 行为保持。
func TestInvoke_OCRBackgroundFileInjection(t *testing.T) {
	dir := t.TempDir()
	ocrBin := writeInjectProbe(t, dir)
	task := injectTask()
	task.Artifacts[plugin.ArtifactBotInstructions] = "只查认证路径的越权"
	task.Artifacts[plugin.ArtifactReviewGuidelines] = "禁报纯风格"

	p := New(plugin.AgentManifest{Name: "ocr", Timeout: 30 * time.Second},
		[]string{ocrBin, "review", "--format", "json"}, "full", nil, &fakePool{dir: dir}, logx.Nop())
	if _, err := p.Invoke(context.Background(), task); err != nil {
		t.Fatalf("Invoke: %v", err)
	}
	probe, _ := os.ReadFile(filepath.Join(dir, "probe.txt"))
	args := string(probe)
	for _, want := range []string{"只查认证路径的越权", "禁报纯风格", "修复登录超时", "数据"} {
		if !strings.Contains(args, want) {
			t.Fatalf("内联背景缺 %q: %s", want, args)
		}
	}

	// 无专岗内容：旧 --background <title>，不写文件。
	task2 := injectTask()
	p2 := New(plugin.AgentManifest{Name: "ocr", Timeout: 30 * time.Second},
		[]string{ocrBin, "review", "--format", "json"}, "full", nil, &fakePool{dir: dir}, logx.Nop())
	if _, err := p2.Invoke(context.Background(), task2); err != nil {
		t.Fatalf("Invoke2: %v", err)
	}
	probe2, _ := os.ReadFile(filepath.Join(dir, "probe.txt"))
	if !strings.Contains(string(probe2), "--background 修复登录超时") {
		t.Fatalf("缺省应回退 --background <title>: %s", probe2)
	}
}

// B2：engine_params 白名单注入 --effort/--rule（规则集落临时文件）；
// cmd 显式声明的 flag 不被覆盖。
func TestInvoke_OCREngineParamsInjection(t *testing.T) {
	dir := t.TempDir()
	ocrBin := writeInjectProbe(t, dir)
	task := injectTask()
	ep, _ := json.Marshal(map[string]any{
		"effort": "high",
		"rules": map[string]any{"rules": []map[string]any{
			{"path": "**/*", "rule": "安全审查：硬编码密钥", "merge_system_rule": true},
		}},
	})
	task.Artifacts[plugin.ArtifactBotEngineParams] = string(ep)

	p := New(plugin.AgentManifest{Name: "ocr", Timeout: 30 * time.Second},
		[]string{ocrBin, "review", "--format", "json"}, "full", nil, &fakePool{dir: dir}, logx.Nop())
	if _, err := p.Invoke(context.Background(), task); err != nil {
		t.Fatalf("Invoke: %v", err)
	}
	probe, _ := os.ReadFile(filepath.Join(dir, "probe.txt"))
	args := string(probe)
	if !strings.Contains(args, "--effort high") {
		t.Fatalf("应注入 --effort high: %s", args)
	}
	if !strings.Contains(args, "--rule ") {
		t.Fatalf("应注入 --rule: %s", args)
	}
	rc, err := os.ReadFile(filepath.Join(dir, "rulecopy.json"))
	if err != nil {
		t.Fatalf("规则文件未拷出: %v", err)
	}
	if !strings.Contains(string(rc), "硬编码密钥") || !strings.Contains(string(rc), "merge_system_rule") {
		t.Fatalf("规则集内容失真: %s", rc)
	}

	// cmd 显式 --effort/--rule 不覆盖。
	p2 := New(plugin.AgentManifest{Name: "ocr", Timeout: 30 * time.Second},
		[]string{ocrBin, "review", "--format", "json", "--effort", "low", "--rule", "given.json"},
		"full", nil, &fakePool{dir: dir}, logx.Nop())
	if _, err := p2.Invoke(context.Background(), task); err != nil {
		t.Fatalf("Invoke2: %v", err)
	}
	probe2, _ := os.ReadFile(filepath.Join(dir, "probe.txt"))
	if strings.Contains(string(probe2), "--effort high") || !strings.Contains(string(probe2), "--effort low") {
		t.Fatalf("显式 effort 不应被覆盖: %s", probe2)
	}
	if got := strings.Count(string(probe2), "--rule"); got != 1 || !strings.Contains(string(probe2), "--rule given.json") {
		t.Fatalf("显式 rule 不应被覆盖: %s", probe2)
	}
}

// B1/B2 注入面补齐：显式 flag 早退、坏 JSON 早退、单侧参数、临时文件失败降级。
func TestOCRInjectArgsEdgeCases(t *testing.T) {
	task := injectTask()
	task.Artifacts[plugin.ArtifactBotInstructions] = "专岗指令"
	// cmd 已设 --background-file → 整段早退（不覆盖）。
	if args := ocrBackgroundArgs([]string{"ocr", "review", "--background-file", "x.md"}, task); args != nil {
		t.Fatalf("显式 background-file 不应再注入: %v", args)
	}
	// 无专岗内容 + 无标题 → 无注入。
	if args := ocrBackgroundArgs([]string{"ocr", "review"}, plugin.Task{}); args != nil {
		t.Fatalf("全空应无注入: %v", args)
	}
	// 坏 JSON 引擎参数 → 无注入不 panic。
	taskBad := injectTask()
	taskBad.Artifacts[plugin.ArtifactBotEngineParams] = "{not json"
	if args, _ := ocrEngineParamArgs([]string{"ocr", "review"}, taskBad); args != nil {
		t.Fatalf("坏 JSON 应无注入: %v", args)
	}
	// 单侧参数：仅 effort / 仅 rules。
	taskEffort := injectTask()
	taskEffort.Artifacts[plugin.ArtifactBotEngineParams] = `{"effort":"low"}`
	if args, cleanup := ocrEngineParamArgs([]string{"ocr", "review"}, taskEffort); len(args) != 2 || args[0] != "--effort" {
		t.Fatalf("仅 effort 应 2 元注入: %v", args)
	} else {
		cleanup()
	}
	taskRules := injectTask()
	taskRules.Artifacts[plugin.ArtifactBotEngineParams] = `{"rules":{"rules":[{"path":"**/*","rule":"r"}]}}`
	if args, cleanup := ocrEngineParamArgs([]string{"ocr", "review"}, taskRules); len(args) != 2 || args[0] != "--rule" {
		t.Fatalf("仅 rules 应 2 元注入: %v", args)
	} else {
		cleanup()
	}
	// 临时目录不可写（TMPDIR 指向不存在路径）→ 规则文件写失败只跳过 --rule，
	// 背景为内联注入不受影响。
	t.Setenv("TMPDIR", filepath.Join(t.TempDir(), "no-such-dir"))
	if args := ocrBackgroundArgs([]string{"ocr", "review"}, task); len(args) != 2 || args[0] != "--background" {
		t.Fatalf("内联背景不受临时目录影响: %v", args)
	}
	if args, cleanup := ocrEngineParamArgs([]string{"ocr", "review"}, taskRules); args != nil {
		cleanup()
		t.Fatalf("规则文件写失败应跳过 --rule: %v", args)
	}
}
