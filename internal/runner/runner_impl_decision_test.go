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
		want     string
	}{
		{"request_changes", 0, 0, DecisionNoGo},
		{"request_changes", 0, 3, DecisionNoGo},
		{"approve", 1, 0, DecisionNoGo}, // critical 意见即使 approve 也必须 No-Go
		{"comment", 2, 0, DecisionNoGo}, // critical 意见强制 No-Go
		{"approve", 0, 0, DecisionGo},
		{"approve", 0, 1, DecisionCondGo},
		{"comment", 0, 0, DecisionCondGo},
		{"", 0, 0, DecisionCondGo},
	}
	for _, c := range cases {
		if got := decisionConclusion(c.verdict, c.critical, c.high); got != c.want {
			t.Fatalf("decisionConclusion(%q,%d,%d)=%q want %q", c.verdict, c.critical, c.high, got, c.want)
		}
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
