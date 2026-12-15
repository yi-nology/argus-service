// runner_impl_decision_test.go —— 决策结论规则与简报分流测试（#137）。
package runner

import (
	"context"
	"strings"
	"testing"

	"github.com/yi-nology/argus/internal/config"
	"github.com/yi-nology/argus/internal/domain"
	"github.com/yi-nology/argus/internal/plugin"
	"github.com/yi-nology/argus/internal/reportmode"
	"github.com/yi-nology/argus/internal/storage"
)

func TestDecisionConclusion(t *testing.T) {
	cases := []struct {
		verdict  string
		critical int
		high     int
		total    int
		want     string
	}{
		{"request_changes", 0, 0, 0, DecisionNoGo},
		{"request_changes", 0, 3, 3, DecisionNoGo},
		{"approve", 1, 0, 1, DecisionNoGo}, // critical 意见即使 approve 也必须 No-Go
		{"comment", 2, 0, 2, DecisionNoGo}, // critical 意见强制 No-Go
		{"approve", 0, 0, 0, DecisionGo},
		{"approve", 0, 1, 1, DecisionCondGo}, // high 存在 → 有条件 Go（必做清单非空）
		{"comment", 0, 0, 3, DecisionGo},     // #202：comment 仅 medium/low → Go（必做清单只收阻断级）
		{"comment", 0, 1, 1, DecisionCondGo}, // comment 有 high → 有条件 Go
		{"comment", 0, 0, 0, DecisionGo},     // comment 零意见 → Go
		{"", 0, 0, 0, DecisionCondGo},
	}
	for _, c := range cases {
		if got := decisionConclusion(c.verdict, c.critical, c.high, c.total, false); got != c.want {
			t.Fatalf("decisionConclusion(%q,%d,%d,%d,false)=%q want %q", c.verdict, c.critical, c.high, c.total, got, c.want)
		}
	}
}

// TestEnsureDecisionChecklist 清单兜底（#202）：占位/空且存在阻断级
// （critical/high）意见 → 规则派生且只列阻断级（critical 先于 high），
// medium/low 不列入；无阻断级时占位原样保留；已有实质清单/无该节/无意见 → 原样。
func TestEnsureDecisionChecklist(t *testing.T) {
	fs := []domain.Finding{
		{Severity: "low", File: "a.go", Line: 1, Comment: "低危项"},
		{Severity: "medium", File: "b.go", Line: 2, Comment: "中危项"},
		{Severity: "high", File: "c.go", Line: 3, Comment: "高危项"},
		{Severity: "critical", File: "d.go", Line: 4, Comment: "致命项"},
	}
	// 占位 → 派生（critical 先于 high；medium/low 不列入）
	brief := "### 声称 ↔ 实际对照\n…\n### 风险摘要\n…\n### 必做清单\n（无阻断项）\n"
	got := ensureDecisionChecklist(brief, fs)
	if !strings.Contains(got, "按阻断级意见规则派生") || strings.Contains(got, "（无阻断项）") {
		t.Fatalf("占位清单应被规则派生替换: %q", got)
	}
	crit, hi := strings.Index(got, "致命项"), strings.Index(got, "高危项")
	if crit < 0 || hi < 0 || crit > hi {
		t.Fatalf("派生清单应按 severity 降序（critical 先于 high）: %q", got)
	}
	if strings.Contains(got, "中危项") || strings.Contains(got, "低危项") {
		t.Fatalf("必做清单不得列入 medium/low（仅建议归风险摘要）: %q", got)
	}
	// 仅 medium/low（无阻断级）→ 占位原样保留（「（无阻断项）」是正确形态）
	medOnly := []domain.Finding{
		{Severity: "medium", File: "b.go", Line: 2, Comment: "中危项"},
		{Severity: "low", File: "a.go", Line: 1, Comment: "低危项"},
	}
	if got := ensureDecisionChecklist(brief, medOnly); got != brief {
		t.Fatalf("无阻断级意见时占位应原样: %q", got)
	}
	// 已有实质清单 → 原样
	real := "### 必做清单\n- 修复网关信任边界\n"
	if got := ensureDecisionChecklist(real, fs); got != real {
		t.Fatalf("实质清单不应被改写: %q", got)
	}
	// 无意见 → 原样（即便占位）
	if got := ensureDecisionChecklist(brief, nil); got != brief {
		t.Fatalf("无意见时占位保留: %q", got)
	}
	// 无该节 → 原样
	noSec := "### 风险摘要\n- [medium] x\n"
	if got := ensureDecisionChecklist(noSec, fs); got != noSec {
		t.Fatalf("无必做清单节应原样: %q", got)
	}
}

// TestDecisionHeadline 头部硬口径行（#202）：阻断/非阻断二值化。
func TestDecisionHeadline(t *testing.T) {
	if got := decisionHeadline("comment", 0, 0, 6, 0, false); !strings.Contains(got, "非阻断") || !strings.Contains(got, "建议 6 条") {
		t.Fatalf("0 高危应非阻断且标建议条数: %q", got)
	}
	if got := decisionHeadline("comment", 1, 2, 3, 0, false); !strings.Contains(got, "阻断") || strings.Contains(got, "非阻断") {
		t.Fatalf("有高危应阻断: %q", got)
	}
	if got := decisionHeadline("request_changes", 0, 0, 0, 0, false); !strings.Contains(got, "阻断") || !strings.Contains(got, "裁决要求修改") {
		t.Fatalf("request_changes 无高危应标阻断（裁决要求修改）: %q", got)
	}
	if got := decisionHeadline("request_changes", 2, 0, 0, 0, false); !strings.Contains(got, "须完成下方必做清单") {
		t.Fatalf("有无阻断级意见应指向必做清单: %q", got)
	}
	if got := decisionHeadline("request_changes", 3, 5, 0, 0, true); !strings.Contains(got, "非阻断（advisory）") {
		t.Fatalf("advisory 应标非阻断（advisory）: %q", got)
	}
}

// TestEnsureRequestChangesChecklist MR#876 实弹回归：request_changes 无
// critical/high 时必做清单占位替换为裁决要求修改说明（消除「阻断+无阻断项」）。
func TestEnsureRequestChangesChecklist(t *testing.T) {
	brief := "### 风险摘要\n- [medium] x\n### 必做清单\n（无阻断项）\n"
	got := ensureRequestChangesChecklist(brief, "request_changes", 0, 0)
	if !strings.Contains(got, decisionRequestChangesNote) || strings.Contains(got, "（无阻断项）") {
		t.Fatalf("request_changes 无高危应替换占位: %q", got)
	}
	// 有阻断级 → 原样（交由 ensureDecisionChecklist 派生）
	if got := ensureRequestChangesChecklist(brief, "request_changes", 1, 0); got != brief {
		t.Fatalf("有 critical 时不应替换: %q", got)
	}
	// 非 request_changes → 原样
	if got := ensureRequestChangesChecklist(brief, "comment", 0, 0); got != brief {
		t.Fatalf("comment 时不应替换: %q", got)
	}
	// 已有实质清单 → 原样
	real := "### 必做清单\n- 修复对比口径\n"
	if got := ensureRequestChangesChecklist(real, "request_changes", 0, 0); got != real {
		t.Fatalf("实质清单不应被改写: %q", got)
	}
}

// TestDecisionReportRequestChangesNoHigh MR#876 回归：request_changes + 1 medium
// → 结论 No-Go、头部「阻断（裁决要求修改）」、必做清单为裁决说明而非无阻断项。
func TestDecisionReportRequestChangesNoHigh(t *testing.T) {
	r := &Runner{Cfg: &config.Config{}}
	out := &plugin.WorkflowOutput{Verdict: "request_changes", Merged: &plugin.MergedFindings{
		Findings: []domain.Finding{{Severity: "medium", File: "a.vue", Line: 109, Comment: "估算口径"}},
	}}
	got := r.buildDecisionReport(testCtx(), storageTaskStub(), prContextStub(), out,
		taskKnobs{reportMode: reportmode.Both})
	if !strings.Contains(got, "结论：**No-Go**") {
		t.Fatalf("request_changes 应 No-Go，got %q", got)
	}
	if !strings.Contains(got, "合入判定：**阻断**（裁决要求修改）｜无 critical/high 级意见") {
		t.Fatalf("头部硬口径不符，got %q", got)
	}
	if !strings.Contains(got, "（简报生成降级：裁决要求修改，无 critical/high 级意见；逐条见下方深度报告）") {
		t.Fatalf("降级必做清单应说明裁决要求修改，got %q", got)
	}
}

// TestDecisionReportMR283Regression MR!283 复盘回归（#202）：comment + 6 条
// medium 且 0 高危 → 结论 Go、头部「非阻断（0 高危）｜建议 6 条」、
// 降级必做清单为「无阻断项」而非把 medium 升格为必做。
func TestDecisionReportMR283Regression(t *testing.T) {
	r := &Runner{Cfg: &config.Config{}}
	out := &plugin.WorkflowOutput{Verdict: "comment", Merged: &plugin.MergedFindings{}}
	for i, f := range []string{"m1.go", "m2.go", "m3.go", "m4.go", "m5.go", "m6.go"} {
		out.Merged.Findings = append(out.Merged.Findings,
			domain.Finding{Severity: "medium", File: f, Line: i + 1, Comment: "中危建议"})
	}
	got := r.buildDecisionReport(testCtx(), storageTaskStub(), prContextStub(), out,
		taskKnobs{reportMode: reportmode.Both})
	if !strings.Contains(got, "结论：**Go**") {
		t.Fatalf("0 高危 comment 应 Go，got %q", got)
	}
	if !strings.Contains(got, "合入判定：**非阻断**（0 高危）｜建议 6 条（medium 6 · low 0）") {
		t.Fatalf("头部硬口径不符，got %q", got)
	}
	if !strings.Contains(got, "（简报生成降级：无阻断项，本次无 critical/high 级意见") {
		t.Fatalf("0 高危降级必做清单应标无阻断项，got %q", got)
	}
}

func TestSeverityCounts(t *testing.T) {
	fs := []domain.Finding{
		{Severity: "critical"}, {Severity: "CRITICAL"},
		{Severity: "high"}, {Severity: "HIGH"}, {Severity: "medium"},
		{Severity: "low"}, {Severity: ""}, {Severity: "bogus"},
	}
	c, h, m, l := severityCounts(fs)
	if c != 2 || h != 2 || m != 1 || l != 3 {
		t.Fatalf("counts=(%d,%d,%d,%d) want (2,2,1,3)——四档计数+词表外归 low", c, h, m, l)
	}
}

func TestBuildDecisionReportModeGate(t *testing.T) {
	r := &Runner{Cfg: &config.Config{}}
	task := storageTaskStub()
	pr := prContextStub()
	out := workflowOutStub()
	knobs := taskKnobs{}

	// detailed（含空=未配置落缺省）→ 空串（零行为漂移）。
	knobs.reportMode = ""
	if got := r.buildDecisionReport(testCtx(), task, pr, out, knobs); got != "" {
		t.Fatalf("未配置应不发简报，got %q", got)
	}
	knobs.reportMode = "detailed"
	if got := r.buildDecisionReport(testCtx(), task, pr, out, knobs); got != "" {
		t.Fatalf("detailed 应不发简报，got %q", got)
	}
	// 非法值经 Resolve 落缺省 detailed → 空串。
	knobs.reportMode = "bogus"
	if got := r.buildDecisionReport(testCtx(), task, pr, out, knobs); got != "" {
		t.Fatalf("非法值应回缺省不发，got %q", got)
	}
	// both 且 LLM 未配置 → 降级规则版（结论段 + 降级说明，无 LLM 三段）。
	knobs.reportMode = reportmode.Both
	got := r.buildDecisionReport(testCtx(), task, pr, out, knobs)
	if !strings.Contains(got, DecisionCondGo) || !strings.Contains(got, "降级") {
		t.Fatalf("both+无 LLM 应出规则降级版，got %q", got)
	}
	// simple 降级文案不得误指“下方深度报告”。
	knobs.reportMode = reportmode.Simple
	gotSimple := r.buildDecisionReport(testCtx(), task, pr, out, knobs)
	if strings.Contains(gotSimple, "深度报告") || !strings.Contains(gotSimple, "控制台") {
		t.Fatalf("simple 降级文案应指引去控制台而非下方深度报告，got %q", gotSimple)
	}
}

func TestBuildDecisionReportHead(t *testing.T) {
	r := &Runner{Cfg: &config.Config{}}
	knobs := taskKnobs{reportMode: reportmode.Both}
	got := r.buildDecisionReport(testCtx(), storageTaskStub(), prContextStub(), workflowOutStub(), knobs)
	if !strings.Contains(got, "abc123") {
		t.Fatalf("简报头应含截短 head，got %q", got)
	}
	if !strings.HasPrefix(got, "## 📋 合入决策简报") {
		t.Fatalf("简报应带标题头，got %q", got)
	}
}

// ---- 测试桩（最小形态；不触 SDK/Store）----
func testCtx() context.Context       { return context.Background() }
func storageTaskStub() *storage.Task { return &storage.Task{ID: "t-test"} }
func prContextStub() *plugin.PRContext {
	return &plugin.PRContext{
		Platform: "gitlab", Owner: "o", Repo: "r", Number: "1",
		Title: "t", HeadSHA: "abc123def4567890",
	}
}
func workflowOutStub() *plugin.WorkflowOutput {
	return &plugin.WorkflowOutput{Verdict: "comment"}
}

// #16 后半批次 4：advisory 语义 + minImpactRisk 风险下限。
func TestDecisionConclusionAdvisory(t *testing.T) {
	// advisory=true：request_changes/critical 不再 No-Go——零意见 Go、有意见 CondGo
	if got := decisionConclusion("request_changes", 3, 5, 8, true); got != DecisionCondGo {
		t.Fatalf("advisory request_changes 应 CondGo，得到 %q", got)
	}
	if got := decisionConclusion("approve", 2, 0, 2, true); got != DecisionCondGo {
		t.Fatalf("advisory critical 应 CondGo，得到 %q", got)
	}
	if got := decisionConclusion("approve", 0, 0, 0, true); got != DecisionGo {
		t.Fatalf("advisory 零意见应 Go，得到 %q", got)
	}
	// advisory=false 保持原语义（回归）
	if got := decisionConclusion("request_changes", 0, 0, 0, false); got != DecisionNoGo {
		t.Fatalf("非 advisory request_changes 应 No-Go，得到 %q", got)
	}
}

func TestRiskBelowFloor(t *testing.T) {
	cases := []struct {
		taskRisk, floor string
		want            bool
	}{
		{"low", "medium", true},     // 风险低于下限 → advisory 化
		{"medium", "medium", false}, // 等档不触发
		{"high", "medium", false},   // 高于下限不触发
		{"", "medium", false},       // 未知风险不触发（防静默漏审）
		{"low", "", false},          // floor 空 = 不限
		{"bogus", "medium", false},  // 词表外不触发
	}
	for _, c := range cases {
		if got := riskBelowFloor(c.taskRisk, c.floor); got != c.want {
			t.Fatalf("riskBelowFloor(%q,%q)=%v want %v", c.taskRisk, c.floor, got, c.want)
		}
	}
}
