// runner_route_test.go —— V15 计划期风险路由：无历史回落默认、报告统计 +
// 风险档权重、成本阈值过滤、人工反馈混入、单 Bot 向后兼容。
package runner

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yi-nology/argus/internal/bot"
	"github.com/yi-nology/argus/internal/config"
	"github.com/yi-nology/argus/internal/plugin"
	"github.com/yi-nology/argus/internal/reviewflow"
	"github.com/yi-nology/argus/internal/reviewintel"
	"github.com/yi-nology/argus/internal/storage"
)

func writeRouteReport(t *testing.T, stats []reviewintel.Stats) string {
	t.Helper()
	rep := reviewintel.Report{SchemaVersion: "argus.intel-report/v1", Bots: make([]reviewintel.BotStat, 0, len(stats))}
	for _, s := range stats {
		rep.Bots = append(rep.Bots, reviewintel.BotStat{
			Bot: s.Bot, Harness: s.Harness, Model: s.Model, Cases: s.Cases,
			VerdictAccuracy: s.VerdictAccuracy, Precision: s.Precision, Recall: s.Recall,
			F1: s.F1, FPRate: s.FPRate, AvgCostUSD: s.AvgCostUSD, AvgLatencyMS: s.AvgLatencyMS,
		})
	}
	raw, err := json.Marshal(rep)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "intel-report.json")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func routeWorkflow(t *testing.T, r *Runner, st *storage.Store, ctx context.Context,
	slug, repo string, step reviewflow.Step) {
	t.Helper()
	step.ID, step.Bot = "review", "route-a"
	wf := publishRunnerWorkflow(t, st, ctx, slug, reviewflow.Config{Name: slug, Steps: []reviewflow.Step{step}})
	bindRunnerWorkflow(t, st, ctx, wf.ID, repo)
}

func setupRouteRunner(t *testing.T) (*Runner, *storage.Store, context.Context) {
	t.Helper()
	r, st := botRunnerService(t)
	ctx := context.Background()
	_ = createRunnerBot(t, st, ctx, "route-a", bot.ExecutionNative, bot.GateAdvisory)
	_ = createRunnerBot(t, st, ctx, "route-b", bot.ExecutionNative, bot.GateAdvisory)
	return r, st, ctx
}

func routeExplanations(t *testing.T, plan *reviewBotPlan) []workflowRouteExplanation {
	t.Helper()
	raw := plan.Artifacts[plugin.ArtifactWorkflowRoute]
	if raw == "" {
		t.Fatalf("缺少 %s artifact: %+v", plugin.ArtifactWorkflowRoute, plan.Artifacts)
	}
	var out []workflowRouteExplanation
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		t.Fatalf("解析 route artifact: %v", err)
	}
	return out
}

func TestWorkflowRouteNoHistoryFallsBackToDefault(t *testing.T) {
	r, st, ctx := setupRouteRunner(t)
	routeWorkflow(t, r, st, ctx, "wf-route", "route", reviewflow.Step{
		Candidates: []string{"route-b", "route-a"}, // 默认回落恒为 bot（route-a）
	})
	pr := &plugin.PRContext{Platform: "github", Owner: "acme", Repo: "route"}
	_, plan, err := r.resolveReviewBots(ctx, nil, pr, botTestDiff(), taskKnobs{})
	if err != nil || plan == nil {
		t.Fatalf("resolve: err=%v plan=%+v", err, plan)
	}
	if plan.Orchestration[0].BotSlug != "route-a" {
		t.Fatalf("无历史应回落默认 Bot route-a，实际 %q", plan.Orchestration[0].BotSlug)
	}
	ex := routeExplanations(t, plan)
	if len(ex) != 1 || !ex[0].Fallback || ex[0].Selected != "route-a" ||
		!strings.Contains(ex[0].Reason, "无历史") {
		t.Fatalf("回落解释异常: %+v", ex)
	}
	if len(ex[0].Candidates) != 2 || ex[0].Candidates[0] != "route-a" || ex[0].Candidates[1] != "route-b" {
		t.Fatalf("候选顺序应默认 bot 打头: %v", ex[0].Candidates)
	}

	// 单 Bot 步骤（无 candidates）不产生 route artifact：向后兼容。
	routeWorkflow(t, r, st, ctx, "wf-route-solo", "route-solo", reviewflow.Step{})
	prSolo := &plugin.PRContext{Platform: "github", Owner: "acme", Repo: "route-solo"}
	_, plan, err = r.resolveReviewBots(ctx, nil, prSolo, botTestDiff(), taskKnobs{})
	if err != nil || plan == nil || plan.Orchestration[0].BotSlug != "route-a" {
		t.Fatalf("单 Bot 步骤: err=%v plan=%+v", err, plan)
	}
	if _, ok := plan.Artifacts[plugin.ArtifactWorkflowRoute]; ok {
		t.Fatalf("单 Bot 步骤不应写 route artifact: %+v", plan.Artifacts)
	}
}

func TestWorkflowRouteReportAndRiskWeights(t *testing.T) {
	r, st, ctx := setupRouteRunner(t)
	report := writeRouteReport(t, []reviewintel.Stats{
		{Bot: "route-a", Harness: "correctness", Cases: 10, VerdictAccuracy: 0.90, FPRate: 0.10, AvgCostUSD: 0.10, AvgLatencyMS: 500},
		{Bot: "route-b", Harness: "correctness", Cases: 10, VerdictAccuracy: 0.70, FPRate: 0.05, AvgCostUSD: 0.005, AvgLatencyMS: 50},
	})
	r.Cfg = &config.Config{IntelReportPath: report}

	// high 风险偏质量 → route-a（准确率 0.90）
	routeWorkflow(t, r, st, ctx, "wf-route-high", "route-high", reviewflow.Step{
		Candidates: []string{"route-a", "route-b"}, RoutePolicy: &reviewflow.RoutePolicy{RiskLevel: "high"},
	})
	prHigh := &plugin.PRContext{Platform: "github", Owner: "acme", Repo: "route-high"}
	_, plan, err := r.resolveReviewBots(ctx, nil, prHigh, botTestDiff(), taskKnobs{})
	if err != nil || plan == nil || plan.Orchestration[0].BotSlug != "route-a" {
		t.Fatalf("high 风险应选 route-a: err=%v plan=%+v", err, plan)
	}
	ex := routeExplanations(t, plan)
	if ex[0].Fallback || ex[0].Risk != "high" || len(ex[0].Ranked) != 2 || !ex[0].Ranked[0].Eligible {
		t.Fatalf("high 风险解释异常: %+v", ex[0])
	}

	// low 风险偏成本/时延 → route-b
	routeWorkflow(t, r, st, ctx, "wf-route-low", "route-low", reviewflow.Step{
		Candidates: []string{"route-a", "route-b"}, RoutePolicy: &reviewflow.RoutePolicy{RiskLevel: "low"},
	})
	prLow := &plugin.PRContext{Platform: "github", Owner: "acme", Repo: "route-low"}
	_, plan, err = r.resolveReviewBots(ctx, nil, prLow, botTestDiff(), taskKnobs{})
	if err != nil || plan == nil || plan.Orchestration[0].BotSlug != "route-b" {
		t.Fatalf("low 风险应选 route-b: err=%v plan=%+v", err, plan)
	}

	// 未配 risk_level 时跟随运行期影响面风险（withImpactRisk）
	routeWorkflow(t, r, st, ctx, "wf-route-impact", "route-impact", reviewflow.Step{
		Candidates: []string{"route-a", "route-b"},
	})
	prImpact := &plugin.PRContext{Platform: "github", Owner: "acme", Repo: "route-impact"}
	_, plan, err = r.resolveReviewBots(ctx, nil, prImpact, botTestDiff(), taskKnobs{}, withImpactRisk("high"))
	if err != nil || plan == nil || plan.Orchestration[0].BotSlug != "route-a" {
		t.Fatalf("运行期 high 风险应选 route-a: err=%v plan=%+v", err, plan)
	}
	_, plan, err = r.resolveReviewBots(ctx, nil, prImpact, botTestDiff(), taskKnobs{}, withImpactRisk("low"))
	if err != nil || plan == nil || plan.Orchestration[0].BotSlug != "route-b" {
		t.Fatalf("运行期 low 风险应选 route-b: err=%v plan=%+v", err, plan)
	}
}

func TestWorkflowRouteMaxCostFiltersCandidate(t *testing.T) {
	r, st, ctx := setupRouteRunner(t)
	r.Cfg = &config.Config{IntelReportPath: writeRouteReport(t, []reviewintel.Stats{
		{Bot: "route-a", Harness: "correctness", Cases: 10, VerdictAccuracy: 0.99, FPRate: 0.0, AvgCostUSD: 0.10, AvgLatencyMS: 10},
		{Bot: "route-b", Harness: "correctness", Cases: 10, VerdictAccuracy: 0.60, FPRate: 0.40, AvgCostUSD: 0.005, AvgLatencyMS: 50},
	})}
	// 无策略：route-a 质量占优被选中
	routeWorkflow(t, r, st, ctx, "wf-route-cost", "route-cost", reviewflow.Step{
		Candidates: []string{"route-a", "route-b"},
	})
	pr := &plugin.PRContext{Platform: "github", Owner: "acme", Repo: "route-cost"}
	_, plan, err := r.resolveReviewBots(ctx, nil, pr, botTestDiff(), taskKnobs{})
	if err != nil || plan == nil || plan.Orchestration[0].BotSlug != "route-a" {
		t.Fatalf("无成本阈值应选 route-a: err=%v plan=%+v", err, plan)
	}
	// 成本上限 $0.05 过滤昂贵候选 → route-b
	routeWorkflow(t, r, st, ctx, "wf-route-cost-cap", "route-cost-cap", reviewflow.Step{
		Candidates:  []string{"route-a", "route-b"},
		RoutePolicy: &reviewflow.RoutePolicy{MaxCostUSD: 0.05},
	})
	prCap := &plugin.PRContext{Platform: "github", Owner: "acme", Repo: "route-cost-cap"}
	_, plan, err = r.resolveReviewBots(ctx, nil, prCap, botTestDiff(), taskKnobs{})
	if err != nil || plan == nil || plan.Orchestration[0].BotSlug != "route-b" {
		t.Fatalf("成本过滤应选 route-b: err=%v plan=%+v", err, plan)
	}
	ex := routeExplanations(t, plan)
	if ex[0].Fallback || !strings.Contains(ex[0].Reason, "route-b") {
		t.Fatalf("成本过滤解释异常: %+v", ex[0])
	}
	foundExcluded := false
	for _, rc := range ex[0].Ranked {
		if rc.Candidate.Bot == "route-a" && strings.Contains(rc.Excluded, "成本") {
			foundExcluded = true
		}
	}
	if !foundExcluded {
		t.Fatalf("解释应包含 route-a 成本过滤原因: %+v", ex[0].Ranked)
	}
}

func TestWorkflowRouteFeedbackShiftsSelection(t *testing.T) {
	r, st, ctx := setupRouteRunner(t)
	r.Cfg = &config.Config{IntelReportPath: writeRouteReport(t, []reviewintel.Stats{
		{Bot: "route-a", Harness: "correctness", Cases: 10, VerdictAccuracy: 0.9, FPRate: 0.1, AvgCostUSD: 0.01, AvgLatencyMS: 100},
		{Bot: "route-b", Harness: "correctness", Cases: 10, VerdictAccuracy: 0.9, FPRate: 0.1, AvgCostUSD: 0.01, AvgLatencyMS: 100},
	})}
	routeWorkflow(t, r, st, ctx, "wf-route-fb", "route-fb", reviewflow.Step{
		Candidates: []string{"route-a", "route-b"},
	})
	pr := &plugin.PRContext{Platform: "github", Owner: "acme", Repo: "route-fb"}
	// 无反馈：统计完全相同 → tie-break 保序选中 route-a
	_, plan, err := r.resolveReviewBots(ctx, nil, pr, botTestDiff(), taskKnobs{})
	if err != nil || plan == nil || plan.Orchestration[0].BotSlug != "route-a" {
		t.Fatalf("同分应保序选 route-a: err=%v plan=%+v", err, plan)
	}
	// 人工反馈：route-a 被标误报、route-b 被标采纳 → route-b 胜出
	for _, fb := range []storage.FindingFeedback{
		{Platform: "github", Owner: "acme", Repo: "route-fb", FindingFP: "fp-a-0001", Bot: "route-a", Harness: "correctness", Label: reviewintel.LabelFalsePositive},
		{Platform: "github", Owner: "acme", Repo: "route-fb", FindingFP: "fp-b-0001", Bot: "route-b", Harness: "correctness", Label: reviewintel.LabelTruePositive},
	} {
		row := fb
		if err := st.UpsertFindingFeedback(ctx, &row); err != nil {
			t.Fatalf("写入反馈失败: %v", err)
		}
	}
	_, plan, err = r.resolveReviewBots(ctx, nil, pr, botTestDiff(), taskKnobs{})
	if err != nil || plan == nil || plan.Orchestration[0].BotSlug != "route-b" {
		t.Fatalf("反馈应把 route-b 推到首位: err=%v plan=%+v", err, plan)
	}
}
