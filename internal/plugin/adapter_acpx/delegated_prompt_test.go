package adapter_acpx

import (
	"context"
	"strings"
	"testing"

	"github.com/yi-nology/argus/internal/plugin"
)

func TestBuildPromptDelegatedRequirementContract(t *testing.T) {
	task := plugin.Task{
		Diff: &plugin.DiffContext{Files: []plugin.DiffFile{{Path: "a.go"}, {Path: "b.go"}}},
		Artifacts: map[string]string{
			plugin.ArtifactDelegatedMode:       "requirement_review",
			plugin.ArtifactRequirementBaseline: `{"acceptance_criteria":[{"id":"AC-1","text":"登录成功"}]}`,
		},
	}
	p := buildPrompt(context.Background(), task, false)
	for _, want := range []string{
		plugin.HarnessSchemaV1,
		`"files_total":2`,
		"AC-1",
		"逐条保留基线 AC 的 id 与 text",
		"不得改写基线",
		"compliance_report.checks 必须覆盖基线每一个 id",
		"usage 只在有真实用量时 reported=true",
	} {
		if !strings.Contains(p, want) {
			t.Fatalf("delegated requirement 提示词缺少 %q\n%s", want, p)
		}
	}
	if strings.Contains(p, "只输出一个 JSON 数组") {
		t.Fatal("delegated 模式不得再要求 JSON 数组契约")
	}
}

func TestBuildPromptDelegatedCodeReviewContract(t *testing.T) {
	task := plugin.Task{
		Diff: &plugin.DiffContext{Files: []plugin.DiffFile{{Path: "a.go"}}},
		Artifacts: map[string]string{
			plugin.ArtifactDelegatedMode: "code_review",
		},
	}
	p := buildPrompt(context.Background(), task, false)
	if !strings.Contains(p, plugin.HarnessSchemaV1) || !strings.Contains(p, "代码审查模式") {
		t.Fatalf("code_review 提示词缺少 envelope 契约：\n%s", p)
	}
	if strings.Contains(p, "逐条保留基线 AC") {
		t.Fatal("code_review 不应要求保留需求基线")
	}
}

func TestBuildPromptNativeKeepsArrayContract(t *testing.T) {
	p := buildPrompt(context.Background(), plugin.Task{
		Diff: &plugin.DiffContext{Files: []plugin.DiffFile{{Path: "a.go"}}},
	}, false)
	if !strings.Contains(p, "只输出一个 JSON 数组") {
		t.Fatalf("native 提示词应保持数组契约：\n%s", p)
	}
	if strings.Contains(p, plugin.HarnessSchemaV1) {
		t.Fatal("native 提示词不应混入 envelope 契约")
	}
}

func TestParseHarnessEnvelopeStripsCodeFence(t *testing.T) {
	raw := "```json\n" +
		`{"schema_version":"argus.harness.review/v1","status":"completed","coverage":{"files_total":1,"files_reviewed":1}}` +
		"\n```"
	res, _, ok, err := parseHarnessEnvelope(raw, "codex")
	if err != nil || !ok {
		t.Fatalf("围栏包裹的 envelope 应可解析：ok=%v err=%v", ok, err)
	}
	if res.Status != plugin.StatusCompleted {
		t.Fatalf("状态映射失真：%+v", res)
	}
	// 有前后缀时不做贪婪抽取：协议违规必须显式失败。
	if _, _, ok, err = parseHarnessEnvelope("前缀\n"+raw+"\n后缀", "codex"); !ok || err == nil {
		t.Fatal("带额外前后缀的 envelope 应协议失败")
	}
}
