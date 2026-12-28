// runner_route.go —— V15 计划期风险路由：多候选步骤按历史 benchmark 报告与
// 线上反馈统计选优（可配置/可解释/无历史回落默认），决策写入任务 artifacts。
package runner

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/yi-nology/argus/internal/plugin"
	"github.com/yi-nology/argus/internal/reviewflow"
	"github.com/yi-nology/argus/internal/reviewintel"
	"github.com/yi-nology/argus/internal/storage"
)

// workflowStepRoute 单步路由决策（保留候选顺序与完整解释面）。
type workflowStepRoute struct {
	Candidates []string
	Decision   reviewintel.Decision
}

// selectWorkflowBot 解析步骤执行 Bot（V15）：
//   - 单候选（既有行为，candidates 为空或仅 1 个）：直接返回候选，不做路由；
//   - 多候选：合并历史 benchmark 报告（Cfg.IntelReportPath）与线上反馈聚合，
//     按影响面风险档与步骤策略 RouteWithRisk 选优；无历史/全过滤回落默认（候选首位）。
//
// 路由永不引入新错误路径——历史缺失/文件损坏/查询失败均回落默认候选。
func selectWorkflowBot(r *Runner, ctx context.Context, st reviewflow.Step, impactRisk string) (string, *workflowStepRoute, error) {
	cands := st.EffectiveCandidates()
	if len(cands) <= 1 {
		if len(cands) == 1 {
			return cands[0], nil, nil
		}
		return "", nil, nil // Validate 已保证 bot 非空（理论不可达）
	}
	stats := workflowRouteStats(r, ctx)
	cfg := workflowRouteConfig(st.RoutePolicy)
	risk := strings.ToLower(strings.TrimSpace(impactRisk))
	if st.RoutePolicy != nil && strings.TrimSpace(st.RoutePolicy.RiskLevel) != "" {
		risk = strings.TrimSpace(st.RoutePolicy.RiskLevel)
	}
	rcands := make([]reviewintel.Candidate, 0, len(cands))
	for _, slug := range cands {
		rcands = append(rcands, reviewintel.Candidate{Bot: slug})
	}
	dec := reviewintel.RouteWithRisk(rcands, stats, cfg, risk)
	selected := strings.TrimSpace(dec.Selected.Bot)
	if selected == "" {
		selected = cands[0]
	}
	return selected, &workflowStepRoute{Candidates: cands, Decision: dec}, nil
}

// workflowRouteStats 历史统计：benchmark 报告（文件缺失/损坏静默忽略）+ 线上
// 反馈聚合（租户隔离由 storage 层注入）。报告缺失时反馈无法单独构成统计基线
// （反馈只调整已有统计的误报分量），行为回落默认候选。
func workflowRouteStats(r *Runner, ctx context.Context) []reviewintel.Stats {
	var stats []reviewintel.Stats
	if r.Cfg != nil && strings.TrimSpace(r.Cfg.IntelReportPath) != "" {
		stats = reviewintel.StatsFromReportFile(strings.TrimSpace(r.Cfg.IntelReportPath))
	}
	if r.Store == nil {
		return stats
	}
	rows, err := r.Store.SummarizeFindingFeedback(ctx, storage.FeedbackFilter{})
	if err != nil {
		if r.Log != nil {
			r.Log.Warn("argus.runner.route_feedback_summary_failed", "error", err.Error())
		}
		return stats
	}
	if len(rows) == 0 {
		return stats
	}
	counts := make([]reviewintel.FeedbackCount, 0, len(rows))
	for _, row := range rows {
		counts = append(counts, reviewintel.FeedbackCount{
			Bot: row.Bot, Harness: row.Harness, Label: row.Label, Count: int(row.Count),
		})
	}
	return reviewintel.MergeFeedbackCounts(stats, counts)
}

// workflowRouteConfig 步骤 RoutePolicy → reviewintel 策略（缺省继承 DefaultRouteConfig）。
// 显式 weights 覆盖基础权重并清除缺省风险档覆盖（统一生效、行为可预期）；
// 未配 weights 时保留缺省风险档（high 偏质量、low 偏成本时延）。
func workflowRouteConfig(p *reviewflow.RoutePolicy) reviewintel.RouteConfig {
	cfg := reviewintel.DefaultRouteConfig()
	if p == nil {
		return cfg
	}
	if p.MaxCostUSD > 0 {
		cfg.MaxCostUSD = p.MaxCostUSD
	}
	if p.MinAccuracy > 0 {
		cfg.MinAccuracy = p.MinAccuracy
	}
	if p.MinCases > 0 {
		cfg.MinCases = p.MinCases
	}
	if p.FeedbackWeight != nil {
		cfg.FeedbackWeight = *p.FeedbackWeight
	}
	if p.Weights != nil {
		cfg.Weights = reviewintel.RouteWeights{
			Accuracy: p.Weights.Accuracy, FalsePositive: p.Weights.FalsePositive,
			Cost: p.Weights.Cost, Latency: p.Weights.Latency,
		}
		cfg.RiskWeights = nil
	}
	return cfg
}

// workflowRouteExplanation 任务 artifacts 里的路由解释条目（排障/审计用）。
type workflowRouteExplanation struct {
	Step       string                        `json:"step"`
	Candidates []string                      `json:"candidates"`
	Selected   string                        `json:"selected"`
	Fallback   bool                          `json:"fallback"`
	Reason     string                        `json:"reason"`
	Risk       string                        `json:"risk,omitempty"`
	Weights    reviewintel.RouteWeights      `json:"weights"`
	Ranked     []reviewintel.RankedCandidate `json:"ranked,omitempty"`
}

// attachWorkflowRouteArtifact 把有路由决策的步骤写为解释 artifact（配置顺序、
// 确定性 JSON）；无多候选步骤时不写键（向后兼容）。
func attachWorkflowRouteArtifact(plan *reviewBotPlan, items []workflowStepItem) {
	if plan == nil || plan.Artifacts == nil {
		return
	}
	explains := make([]workflowRouteExplanation, 0, len(items))
	for _, it := range items {
		if it.route == nil {
			continue
		}
		d := it.route.Decision
		explains = append(explains, workflowRouteExplanation{
			Step: it.step.ID, Candidates: it.route.Candidates,
			Selected: d.Selected.Bot, Fallback: d.Fallback, Reason: d.Reason,
			Risk: d.Risk, Weights: d.Weights, Ranked: d.Ranked,
		})
	}
	if len(explains) == 0 {
		return
	}
	raw, err := json.Marshal(explains)
	if err != nil {
		return
	}
	plan.Artifacts[plugin.ArtifactWorkflowRoute] = string(raw)
}
