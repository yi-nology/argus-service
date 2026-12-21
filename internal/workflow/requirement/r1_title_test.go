package requirement

import (
	"context"
	"strings"
	"testing"

	"github.com/yi-nology/argus/internal/plugin"
)

// TestParseRequirement_IncludesPRTitle PR 标题是重要需求来源：空描述 PR 若只喂
// 分支名给 R1 往往产出空 AC → 强制 R5.3；标题必须与描述一起进数据区。
func TestParseRequirement_IncludesPRTitle(t *testing.T) {
	fm := &fakeChatModel{final: specJSON(1)}
	wf := newTestWorkflow(fm, 1000, 500)
	task := plugin.Task{PR: plugin.PRContext{
		Title:      "修复登录超时并补充重试",
		Body:       "登录接口超时 30 秒，需要重试。",
		HeadBranch: "feature/login-retry",
	}}
	spec, err := wf.ParseRequirement(context.Background(), task)
	if err != nil {
		t.Fatal(err)
	}
	if len(spec.ACs) != 1 {
		t.Fatalf("AC 数不符: %+v", spec.ACs)
	}
	user := fm.calls[len(fm.calls)-1][1].Content
	if !strings.Contains(user, "PR 标题") || !strings.Contains(user, "修复登录超时并补充重试") {
		t.Fatalf("R1 输入缺少 PR 标题: %.500s", user)
	}
	if !strings.Contains(user, "PR 描述") || !strings.Contains(user, "登录接口超时") {
		t.Fatalf("R1 输入缺少 PR 描述: %.500s", user)
	}
}

// TestParseRequirement_TitleOnly 描述为空但标题存在：不得走"需求源全缺"捷径，
// 应把标题送进 R1 解析。
func TestParseRequirement_TitleOnly(t *testing.T) {
	fm := &fakeChatModel{final: specJSON(1)}
	wf := newTestWorkflow(fm, 1000, 500)
	task := plugin.Task{PR: plugin.PRContext{
		Title:      "为 Add 函数补充边界校验",
		HeadBranch: "feature/x",
	}}
	if _, err := wf.ParseRequirement(context.Background(), task); err != nil {
		t.Fatal(err)
	}
	if len(fm.calls) != 1 {
		t.Fatalf("应调用 R1 1 次，got %d", len(fm.calls))
	}
	if user := fm.calls[0][1].Content; !strings.Contains(user, "为 Add 函数补充边界校验") {
		t.Fatalf("标题未进入 R1 输入: %.300s", user)
	}
}

// TestR1PromptValidationACDiscipline R1 不应把“测试全部通过/typecheck 通过”等
// 验证结果声明作为验收条目（R3 无执行能力，只会 unverifiable → R5.3）。
func TestR1PromptValidationACDiscipline(t *testing.T) {
	for _, want := range []string{"执行结果类声明", "无需进 ambiguous"} {
		if !strings.Contains(r1System, want) {
			t.Fatalf("r1System 缺约束 %q", want)
		}
	}
}

// TestReqRefTextIncludesTitle PR 标题里的 fixes #N 也必须抽成关联 issue。
func TestReqRefTextIncludesTitle(t *testing.T) {
	refs := extractIssueRefs(reqRefText(plugin.PRContext{Title: "fixes #42 修复超时"}))
	if len(refs) != 1 || refs[0] != "42" {
		t.Fatalf("标题 issue 引用未提取: %v", refs)
	}
}

// TestR1PromptShortActionableRewrite 简短但语义明确的需求也应尽量改写成 AC，
// 不要仅因简短/笼统就塞进 ambiguous 触发 R5.3。
func TestR1PromptShortActionableRewrite(t *testing.T) {
	for _, want := range []string{"保持旧布局兼容", "更新文档", "不要仅因简短"} {
		if !strings.Contains(r1System, want) {
			t.Fatalf("r1System 缺约束 %q", want)
		}
	}
}
