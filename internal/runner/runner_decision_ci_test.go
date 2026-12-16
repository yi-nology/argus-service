package runner

import (
	"strings"
	"testing"

	"github.com/yi-nology/argus/internal/config"
	"github.com/yi-nology/argus/internal/plugin"
	"github.com/yi-nology/argus/internal/reportmode"
	"github.com/yi-nology/argus/internal/reposettings"
)

func TestDecisionCILabel(t *testing.T) {
	cases := map[string]string{
		"success":   "✅ CI 通过",
		"failure":   "❌ CI 失败",
		"error":     "❌ CI 失败",
		"canceled":  "⏹ CI 已取消",
		"pending":   "⏳ CI 进行中",
		"running":   "⏳ CI 进行中",
		"":          "— 未取到",
		"bogus":     "— 未取到",
		" FAILURE ": "❌ CI 失败",
	}
	for in, want := range cases {
		if got := decisionCILabel(in); got != want {
			t.Errorf("decisionCILabel(%q) = %q, want %q", in, got, want)
		}
	}
	if decisionCILlmStatus("") != "" || decisionCILlmStatus("bogus") != "" {
		t.Fatal("未取到/未知态不应写入 LLM 输入")
	}
	if decisionCILlmStatus("failure") != "❌ CI 失败" {
		t.Fatal("failure 应返回展示文本")
	}
}

func TestApplyDecisionCIPolicy(t *testing.T) {
	// display 默认：任何 CI 状态都不改结论。
	for _, st := range []string{"failure", "error", "success", "", "pending"} {
		r := applyDecisionCIPolicy(DecisionGo, st, "")
		if r.Conclusion != DecisionGo || r.HeadlineOverride != "" || r.Policy != reposettings.DecisionCIPolicyDisplay {
			t.Fatalf("display %q 不应改结论: %+v", st, r)
		}
	}
	// degrade：Go→有条件 Go；已有 CondGo/NoGo 保持并给原因。
	if r := applyDecisionCIPolicy(DecisionGo, "failure", "degrade"); r.Conclusion != DecisionCondGo || !strings.Contains(r.HeadlineOverride, "有条件 Go") || !strings.Contains(r.Reason, "degrade") {
		t.Fatalf("degrade Go: %+v", r)
	}
	if r := applyDecisionCIPolicy(DecisionCondGo, "error", "degrade"); r.Conclusion != DecisionCondGo || r.HeadlineOverride != "" || r.Reason == "" {
		t.Fatalf("degrade CondGo: %+v", r)
	}
	if r := applyDecisionCIPolicy(DecisionNoGo, "failure", "degrade"); r.Conclusion != DecisionNoGo || r.Reason == "" {
		t.Fatalf("degrade NoGo: %+v", r)
	}
	// block：CI 失败直接 No-Go。
	if r := applyDecisionCIPolicy(DecisionGo, "failure", "block"); r.Conclusion != DecisionNoGo || !strings.Contains(r.HeadlineOverride, "阻断") {
		t.Fatalf("block: %+v", r)
	}
	if r := applyDecisionCIPolicy(DecisionCondGo, "error", "block"); r.Conclusion != DecisionNoGo {
		t.Fatalf("block error: %+v", r)
	}
	// 非失败/未取到状态永不触发 degrade/block。
	for _, st := range []string{"success", "pending", "running", "canceled", "", "weird"} {
		if r := applyDecisionCIPolicy(DecisionGo, st, "degrade"); r.Conclusion != DecisionGo || r.Reason != "" {
			t.Fatalf("degrade 不应因 %q 触发: %+v", st, r)
		}
		if r := applyDecisionCIPolicy(DecisionGo, st, "block"); r.Conclusion != DecisionGo || r.Reason != "" {
			t.Fatalf("block 不应因 %q 触发: %+v", st, r)
		}
	}
	// 非法策略回落 display。
	if r := applyDecisionCIPolicy(DecisionGo, "failure", "bogus"); r.Conclusion != DecisionGo || r.Policy != reposettings.DecisionCIPolicyDisplay {
		t.Fatalf("非法策略应回落 display: %+v", r)
	}
}

func TestEnsureDecisionCIChecklist(t *testing.T) {
	ci := applyDecisionCIPolicy(DecisionGo, "failure", "degrade")
	placeholder := "### 风险摘要\n- x\n### 必做清单\n（无阻断项）\n"
	got := ensureDecisionCIChecklist(placeholder, ci)
	if !strings.Contains(got, "- [CI] 修复流水线失败状态（当前 ❌ CI 失败）") || strings.Contains(got, "（无阻断项）") {
		t.Fatalf("占位清单应替换为 CI 项: %q", got)
	}
	real := "### 风险摘要\n- x\n### 必做清单\n- 修复业务缺陷\n"
	got = ensureDecisionCIChecklist(real, ci)
	if !strings.Contains(got, "- [CI]") || !strings.Contains(got, "- 修复业务缺陷") {
		t.Fatalf("实质清单应前置 CI 项且保留原项: %q", got)
	}
	if strings.Index(got, "- [CI]") > strings.Index(got, "- 修复业务缺陷") {
		t.Fatalf("CI 项应前置: %q", got)
	}
	if again := ensureDecisionCIChecklist(got, ci); again != got {
		t.Fatalf("重复调用不应叠加: %q", again)
	}
	noSec := "### 风险摘要\n- x\n"
	if got := ensureDecisionCIChecklist(noSec, ci); !strings.Contains(got, "### 必做清单") || !strings.Contains(got, "- [CI]") {
		t.Fatalf("无清单节应补节: %q", got)
	}
	display := applyDecisionCIPolicy(DecisionGo, "failure", "")
	if got := ensureDecisionCIChecklist(real, display); got != real {
		t.Fatalf("display 不应改清单: %q", got)
	}
}

func TestDecisionReportCIStatus(t *testing.T) {
	r := &Runner{Cfg: &config.Config{}}
	base := func(ci string) *plugin.PRContext {
		pr := prContextStub()
		pr.CIStatus = ci
		return pr
	}
	approveOut := func() *plugin.WorkflowOutput { return &plugin.WorkflowOutput{Verdict: "approve"} }
	// display（默认）：CI 失败仅展示头行，结论仍 Go（不改变既有行为）。
	got := r.buildDecisionReport(testCtx(), storageTaskStub(), base("failure"), approveOut(),
		taskKnobs{reportMode: reportmode.Both})
	if !strings.Contains(got, "结论：**Go**｜流水线：❌ CI 失败") {
		t.Fatalf("display 头行应展示流水线且结论不变: %q", got)
	}
	if !strings.Contains(got, "合入判定：**非阻断**（0 高危）") {
		t.Fatalf("display 头口径不应变: %q", got)
	}
	// 未取到：显示「— 未取到」且不触发策略。
	got = r.buildDecisionReport(testCtx(), storageTaskStub(), base(""), approveOut(),
		taskKnobs{reportMode: reportmode.Both, decisionCIPolicy: "degrade"})
	if !strings.Contains(got, "流水线：— 未取到") || !strings.Contains(got, "结论：**Go**") {
		t.Fatalf("未取到 CI 不应触发 degrade: %q", got)
	}
	// degrade：CI 失败 → 有条件 Go + 头部原因 + 必做清单 CI 项。
	got = r.buildDecisionReport(testCtx(), storageTaskStub(), base("failure"), approveOut(),
		taskKnobs{reportMode: reportmode.Both, decisionCIPolicy: "degrade"})
	for _, want := range []string{
		"结论：**有条件 Go**｜流水线：❌ CI 失败",
		"合入判定：**有条件 Go**（CI 失败，按策略降级",
		"- [CI] 修复流水线失败状态（当前 ❌ CI 失败）",
		"- 流水线：❌ CI 失败（CI 失败，请先确认流水线兜底）",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("degrade 缺 %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "（无阻断项）") {
		t.Fatalf("degrade 不应留下无阻断项占位:\n%s", got)
	}
	// block：CI error 也触发 No-Go + 阻断头 + CI 清单项。
	got = r.buildDecisionReport(testCtx(), storageTaskStub(), base("error"), approveOut(),
		taskKnobs{reportMode: reportmode.Both, decisionCIPolicy: "block"})
	for _, want := range []string{
		"结论：**No-Go**｜流水线：❌ CI 失败",
		"合入判定：**阻断**（CI 失败：按策略直接 No-Go）",
		"- [CI] 修复流水线失败状态（当前 ❌ CI 失败）",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("block 缺 %q:\n%s", want, got)
		}
	}
	// CI 通过：即使 block 也不触发，结论保持 Go。
	got = r.buildDecisionReport(testCtx(), storageTaskStub(), base("success"), approveOut(),
		taskKnobs{reportMode: reportmode.Both, decisionCIPolicy: "block"})
	if !strings.Contains(got, "结论：**Go**｜流水线：✅ CI 通过") || strings.Contains(got, "- [CI]") {
		t.Fatalf("CI 通过不应触发 block: %q", got)
	}
}
