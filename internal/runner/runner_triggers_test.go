package runner

import (
	"testing"

	"github.com/yi-nology/argus/internal/bot"
	"github.com/yi-nology/argus/internal/reviewflow"
)

func TestReviewBotTriggerMatchModes(t *testing.T) {
	files := []string{"internal/auth/login.go"}
	labels := []string{"security"}

	// any（缺省）：任一已配置类型命中即参与。
	if !reviewBotTriggerHit(bot.Triggers{
		Paths: []string{"internal/auth/**"}, Labels: []string{"ops"},
	}, files, labels, "cr.opened") {
		t.Fatal("match=any 时 path 命中应参与")
	}
	// all：labels 未命中 → 不参与。
	if reviewBotTriggerHit(bot.Triggers{
		Match: bot.MatchAll, Paths: []string{"internal/auth/**"}, Labels: []string{"ops"},
	}, files, labels, "cr.opened") {
		t.Fatal("match=all 时 labels 未命中不应参与")
	}
	// all：全部维度命中 → 参与。
	if !reviewBotTriggerHit(bot.Triggers{
		Match: bot.MatchAll, Paths: []string{"internal/auth/**"},
		Labels: []string{"security"}, Events: []string{"cr.opened"},
	}, files, labels, "cr.opened") {
		t.Fatal("match=all 全维度命中应参与")
	}
	// 空触发器永不触发（Bot 是显式专家，不是默认候选）。
	if reviewBotTriggerHit(bot.Triggers{}, files, labels, "cr.opened") {
		t.Fatal("空触发器不应参与")
	}
	// CLI/手动任务 eventType 为空：events 条件按命中处理（不静默跳过）。
	if !reviewBotTriggerHit(bot.Triggers{Events: []string{"cr.opened"}}, nil, nil, "") {
		t.Fatal("eventType 为空时 events 条件应放行手工任务")
	}
}

func TestWorkflowWhenMatchModes(t *testing.T) {
	files := []string{"a.go"}
	labels := []string{"security"}

	// 缺省 all：labels 未命中 → 不参与。
	if workflowWhenMatch(reviewflow.When{
		Paths: []string{"**/*.go"}, Labels: []string{"ops"},
	}, files, labels, "") {
		t.Fatal("when 缺省 all 时 labels 未命中不应参与")
	}
	// any：path 命中即参与。
	if !workflowWhenMatch(reviewflow.When{
		Match: reviewflow.MatchAny, Paths: []string{"**/*.go"}, Labels: []string{"ops"},
	}, files, labels, "") {
		t.Fatal("when match=any 时 path 命中应参与")
	}
	// all 全维度命中。
	if !workflowWhenMatch(reviewflow.When{
		Match: reviewflow.MatchAll, Paths: []string{"**/*.go"}, Labels: []string{"security"},
	}, files, labels, "") {
		t.Fatal("when match=all 全维度命中应参与")
	}
	// 全空 = 总是参与。
	if !workflowWhenMatch(reviewflow.When{}, nil, nil, "") {
		t.Fatal("空条件应参与")
	}
}

func TestWorkflowWhenMatchImpactRisk(t *testing.T) {
	high := reviewflow.When{MinImpactRisk: reviewflow.RiskHigh}
	if workflowWhenMatch(high, nil, nil, "", "medium") {
		t.Fatal("风险低于下限不应参与")
	}
	if !workflowWhenMatch(high, nil, nil, "", "high") {
		t.Fatal("风险达到下限应参与")
	}
	// 风险未知（影响面关闭/构建失败）：fail-open 参与，避免静默漏审。
	if !workflowWhenMatch(high, nil, nil, "") {
		t.Fatal("风险未知应按参与处理")
	}
	if !workflowWhenMatch(reviewflow.When{MinImpactRisk: reviewflow.RiskLow}, nil, nil, "", "low") {
		t.Fatal("风险等于下限应参与")
	}
}

func TestImpactRiskFromArtifacts(t *testing.T) {
	if got := impactRiskFromArtifacts(nil); got != "" {
		t.Fatalf("空 artifacts 应返回空：%q", got)
	}
	if got := impactRiskFromArtifacts(map[string]string{"impact_view": `{"risk":{"level":"HIGH"}}`}); got != "high" {
		t.Fatalf("风险等级应归一化：%q", got)
	}
	if got := impactRiskFromArtifacts(map[string]string{"impact_view": `{"risk":{"level":"critical"}}`}); got != "" {
		t.Fatalf("词表外等级应按未知处理：%q", got)
	}
	if got := impactRiskFromArtifacts(map[string]string{"impact_view": "{"}); got != "" {
		t.Fatalf("坏 JSON 应按未知处理：%q", got)
	}
}
