package reviewintel

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func routeStats() []Stats {
	return []Stats{
		{Bot: "bot-strong", Harness: "correctness", Model: "strong-v1", Cases: 5,
			VerdictAccuracy: 1, Precision: 1, Recall: 1, F1: 1, FPRate: 0,
			AvgCostUSD: 0.012, AvgLatencyMS: 80, FeedbackTruePos: 3},
		{Bot: "bot-fast", Harness: "correctness", Model: "fast-v1", Cases: 5,
			VerdictAccuracy: 0.8, Precision: 0, Recall: 0, F1: 0, FPRate: 1,
			AvgCostUSD: 0.002, AvgLatencyMS: 15, FeedbackFalsePos: 2},
	}
}

func twoCandidates() []Candidate {
	return []Candidate{
		{Bot: "bot-strong", Harness: "correctness"},
		{Bot: "bot-fast", Harness: "correctness"},
	}
}

func TestRouteNoHistoryFallback(t *testing.T) {
	cands := twoCandidates()
	dec := RouteWithRisk(cands, nil, DefaultRouteConfig(), RiskHigh)
	if !dec.Fallback || dec.Selected.Bot != "bot-strong" {
		t.Fatalf("无历史应回落默认候选首位: %+v", dec)
	}
	if !strings.Contains(dec.Reason, "无历史") {
		t.Fatalf("原因应明确无历史回落: %q", dec.Reason)
	}
	if len(dec.Ranked) != 2 || dec.Ranked[0].Eligible {
		t.Fatalf("无历史候选应标不可用: %+v", dec.Ranked)
	}
	// 空候选/空 Bot 防御
	if dec := RouteWithRisk(nil, routeStats(), DefaultRouteConfig(), RiskLow); dec.Selected.Bot != "" || !strings.Contains(dec.Reason, "无候选") {
		t.Fatalf("空候选结论不符: %+v", dec)
	}
	if dec := RouteWithRisk([]Candidate{{Bot: " "}, {Harness: "x"}}, routeStats(), DefaultRouteConfig(), ""); dec.Selected.Bot != "" {
		t.Fatalf("无有效 bot 候选应维持默认空结论: %+v", dec)
	}
}

func TestRouteSelectsByRiskAndQuality(t *testing.T) {
	cfg := DefaultRouteConfig()
	// 高风险：质量/误报权重高 → strong 胜出
	high := RouteWithRisk(twoCandidates(), routeStats(), cfg, RiskHigh)
	if high.Fallback || high.Selected.Bot != "bot-strong" || high.Score <= 0 {
		t.Fatalf("high 风险应选 strong: %+v", high)
	}
	if !strings.Contains(high.Reason, "策略选择 bot-strong") || high.Weights.Accuracy != 0.65 {
		t.Fatalf("解释面不符: reason=%q weights=%+v", high.Reason, high.Weights)
	}
	// 低风险：成本/时延权重升高 → fast 胜出（成本 0.002 vs 0.012、时延 15 vs 80）
	low := RouteWithRisk(twoCandidates(), routeStats(), cfg, RiskLow)
	if low.Fallback || low.Selected.Bot != "bot-fast" {
		t.Fatalf("low 风险应选 fast: %+v", low)
	}
	if low.Weights.Cost != 0.25 || low.Weights.Latency != 0.15 {
		t.Fatalf("low 生效权重不符: %+v", low.Weights)
	}
	// 自定义风险权重可配置并覆盖默认
	custom := DefaultRouteConfig()
	custom.RiskWeights = map[string]RouteWeights{RiskMedium: {Accuracy: 0.99}}
	med := RouteWithRisk(twoCandidates(), routeStats(), custom, RiskMedium)
	if med.Weights.Accuracy != 0.99 || med.Selected.Bot != "bot-strong" {
		t.Fatalf("自定义风险权重不生效: %+v", med)
	}
	// 未知风险档落基础权重（deterministic）
	unknown := RouteWithRisk(twoCandidates(), routeStats(), cfg, "bogus")
	if unknown.Weights != cfg.Weights {
		t.Fatalf("未知风险应落基础权重: got %+v want %+v", unknown.Weights, cfg.Weights)
	}
	// 同分 tie-break 保持候选输入顺序（幂等）
	tieStats := []Stats{
		{Bot: "bot-a", Cases: 3, VerdictAccuracy: 0.8, AvgCostUSD: 0.01, AvgLatencyMS: 10},
		{Bot: "bot-b", Cases: 3, VerdictAccuracy: 0.8, AvgCostUSD: 0.01, AvgLatencyMS: 10},
	}
	rev := []Candidate{{Bot: "bot-b"}, {Bot: "bot-a"}}
	tie := RouteWithRisk(rev, tieStats, RouteConfig{Weights: DefaultWeights()}, "")
	if tie.Selected.Bot != "bot-b" {
		t.Fatalf("同分应保持候选顺序（首个）: %+v", tie.Selected)
	}
}

func TestRouteFiltersAndFallback(t *testing.T) {
	cfg := DefaultRouteConfig()
	cfg.MaxCostUSD = 0.005
	dec := RouteWithRisk(twoCandidates(), routeStats(), cfg, RiskHigh)
	if dec.Fallback || dec.Selected.Bot != "bot-fast" {
		t.Fatalf("成本上限应过滤 strong 并选 fast: %+v", dec)
	}
	cfg2 := DefaultRouteConfig()
	cfg2.MinAccuracy = 0.9
	dec2 := RouteWithRisk(twoCandidates(), routeStats(), cfg2, RiskLow)
	if dec2.Fallback || dec2.Selected.Bot != "bot-strong" {
		t.Fatalf("准确率下限应过滤 fast 并选 strong: %+v", dec2)
	}
	// 全部被过滤 → 回落默认候选首位 + fallback 原因
	cfg3 := DefaultRouteConfig()
	cfg3.MinAccuracy = 1.1
	dec3 := RouteWithRisk(twoCandidates(), routeStats(), cfg3, RiskLow)
	if !dec3.Fallback || dec3.Selected.Bot != "bot-strong" || !strings.Contains(dec3.Reason, "过滤") {
		t.Fatalf("全部过滤应回落默认: %+v", dec3)
	}
	if dec3.Ranked[0].Excluded == "" && dec3.Ranked[1].Excluded == "" {
		t.Fatalf("应记录排除原因: %+v", dec3.Ranked)
	}
}

func TestRouteFeedbackInfluenceAndAggregation(t *testing.T) {
	// 两候选 benchmark 指标完全相同：唯一差异是人工反馈误报率。
	stats := []Stats{
		{Bot: "bot-a", Cases: 4, VerdictAccuracy: 0.8, FPRate: 0, AvgCostUSD: 0.01, AvgLatencyMS: 20,
			FeedbackTruePos: 10, FeedbackFalsePos: 0},
		{Bot: "bot-b", Cases: 4, VerdictAccuracy: 0.8, FPRate: 0, AvgCostUSD: 0.01, AvgLatencyMS: 20,
			FeedbackTruePos: 0, FeedbackFalsePos: 10},
	}
	cands := []Candidate{{Bot: "bot-b"}, {Bot: "bot-a"}}
	noFB := RouteConfig{Weights: DefaultWeights()}
	decNoFB := RouteWithRisk(cands, stats, noFB, "")
	if decNoFB.Selected.Bot != "bot-b" {
		t.Fatalf("FeedbackWeight=0 时同分按候选顺序 bot-b 胜出: %+v", decNoFB)
	}
	withFB := DefaultRouteConfig() // FeedbackWeight=0.5
	decFB := RouteWithRisk(cands, stats, withFB, RiskHigh)
	if decFB.Selected.Bot != "bot-a" {
		t.Fatalf("人工反馈误报应使 bot-a 胜出: %+v", decFB)
	}
	// MergeFeedbackCounts：按 bot/harness 匹配合并，只计 TP/FP
	merged := MergeFeedbackCounts(stats, []FeedbackCount{
		{Bot: "bot-a", Harness: "correctness", Label: LabelFalsePositive, Count: 5},
		{Bot: "bot-a", Label: LabelByDesign, Count: 99},
		{Bot: "bot-b", Label: LabelTruePositive, Count: 7},
	})
	if merged[0].FeedbackFalsePos != 5 || merged[0].FeedbackTruePos != 10 {
		t.Fatalf("bot-a 合并不符: %+v", merged[0])
	}
	if merged[1].FeedbackTruePos != 7 || merged[1].FeedbackFalsePos != 10 {
		t.Fatalf("bot-b 合并不符: %+v", merged[1])
	}
	// 同一 bot 多条统计按 cases 加权聚合
	multi := []Stats{
		{Bot: "bot-x", Harness: "correctness", Cases: 1, VerdictAccuracy: 1, AvgCostUSD: 0.01, AvgLatencyMS: 10},
		{Bot: "bot-x", Harness: "correctness", Cases: 3, VerdictAccuracy: 0, AvgCostUSD: 0.03, AvgLatencyMS: 30},
	}
	dec := RouteWithRisk([]Candidate{{Bot: "bot-x"}}, multi, DefaultRouteConfig(), RiskHigh)
	if dec.Fallback || len(dec.Ranked) != 1 {
		t.Fatalf("加权聚合路由失败: %+v", dec)
	}
	if dec.Ranked[0].Accuracy < 0.249 || dec.Ranked[0].Accuracy > 0.251 ||
		dec.Ranked[0].Stats.AvgCostUSD < 0.0249 || dec.Ranked[0].Stats.AvgCostUSD > 0.0251 ||
		dec.Ranked[0].Stats.Cases != 4 {
		t.Fatalf("加权聚合结果不符: %+v", dec.Ranked[0])
	}
	// harness 收窄不匹配 → 无历史回落
	decMiss := RouteWithRisk([]Candidate{{Bot: "bot-x", Harness: "security"}}, multi, DefaultRouteConfig(), "")
	if !decMiss.Fallback {
		t.Fatalf("harness 不匹配应视为无历史: %+v", decMiss)
	}
}

func TestStatsFromReportAndFile(t *testing.T) {
	if StatsFromReport(nil) != nil {
		t.Fatal("nil 报告应返回 nil")
	}
	rep := &Report{Bots: []BotStat{{
		Bot: "bot-strong", Harness: "correctness", Model: "strong-v1", Cases: 5,
		VerdictAccuracy: 1, Precision: 1, Recall: 1, F1: 1, FPRate: 0,
		AvgCostUSD: 0.012, AvgLatencyMS: 80, FeedbackTruePos: 3, FeedbackFalsePos: 1,
	}}}
	stats := StatsFromReport(rep)
	if len(stats) != 1 || stats[0].Bot != "bot-strong" || stats[0].FeedbackTruePos != 3 || stats[0].FeedbackFalsePos != 1 {
		t.Fatalf("StatsFromReport 不符: %+v", stats)
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "report.json")
	raw, _ := json.Marshal(rep)
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	if got := StatsFromReportFile(path); len(got) != 1 || got[0].Bot != "bot-strong" {
		t.Fatalf("StatsFromReportFile 不符: %+v", got)
	}
	if StatsFromReportFile("") != nil || StatsFromReportFile(filepath.Join(dir, "missing.json")) != nil {
		t.Fatal("空/缺失路径应按无历史返回 nil")
	}
	if err := os.WriteFile(path, []byte("{bad"), 0o644); err != nil {
		t.Fatal(err)
	}
	if StatsFromReportFile(path) != nil {
		t.Fatal("损坏报告应按无历史返回 nil")
	}
	if _, err := LoadReport(path); err == nil {
		t.Fatal("LoadReport 对损坏 JSON 应报错")
	}
}

func TestRouteConfigNormalizeAndWeights(t *testing.T) {
	cfg := RouteConfig{Weights: RouteWeights{Accuracy: -1, Cost: 0}, RiskWeights: map[string]RouteWeights{RiskLow: {Accuracy: 0, Cost: 0}}, FeedbackWeight: 2, MinCases: 0}.normalize()
	if cfg.Weights != DefaultWeights() {
		t.Fatalf("负/零权重应回落默认: %+v", cfg.Weights)
	}
	if cfg.MinCases != 1 || cfg.FeedbackWeight != 1 {
		t.Fatalf("MinCases/FeedbackWeight 归一不符: %+v", cfg)
	}
	if w := EffectiveWeights(RouteConfig{RiskWeights: map[string]RouteWeights{RiskLow: {Accuracy: -1}}}, RiskLow); w != DefaultWeights() {
		t.Fatalf("风险权重负值应夹 0 后回落默认: %+v", w)
	}
	if w := clampWeights(RouteWeights{Accuracy: -5, Cost: 2}); w.Accuracy != 0 || w.Cost != 2 {
		t.Fatalf("clampWeights 不符: %+v", w)
	}
	if clamp01(-1) != 0 || clamp01(2) != 1 || clamp01(0.5) != 0.5 {
		t.Fatal("clamp01 不符")
	}
	// 报告生成时钟可注入（routing 测试顺带覆盖零值场景）
	rep, err := Run(context.Background(), nil, nil, nil, Options{Now: func() time.Time { return time.Unix(0, 0) }})
	if err == nil || rep != nil {
		t.Fatalf("非法入参应报错: rep=%v err=%v", rep, err)
	}
}

// TestRouteMinCasesThreshold min_cases 必须参与候选可用判定：小样本候选即使
// 质量满分也不得绕过样本门槛；阈值 1 时正常参与。
func TestRouteMinCasesThreshold(t *testing.T) {
	cands := []Candidate{{Bot: "tiny"}, {Bot: "strong"}}
	stats := []Stats{
		{Bot: "tiny", Cases: 1, VerdictAccuracy: 1, FPRate: 0, AvgCostUSD: 0.001, AvgLatencyMS: 5},
		{Bot: "strong", Cases: 5, VerdictAccuracy: 0.9, FPRate: 0.1, AvgCostUSD: 0.01, AvgLatencyMS: 50},
	}
	cfg := DefaultRouteConfig()
	cfg.MinCases = 5
	dec := RouteWithRisk(cands, stats, cfg, RiskHigh)
	if dec.Selected.Bot != "strong" {
		t.Fatalf("min_cases=5 应排除 1 样本 tiny: selected=%s ranked=%+v", dec.Selected.Bot, dec.Ranked)
	}
	for _, rc := range dec.Ranked {
		if rc.Candidate.Bot == "tiny" && (rc.Eligible || !strings.Contains(rc.Excluded, "样本数")) {
			t.Fatalf("tiny 应标不可用且原因含样本数: %+v", rc)
		}
	}
	cfg.MinCases = 1
	dec1 := RouteWithRisk(cands, stats, cfg, RiskHigh)
	if dec1.Selected.Bot != "tiny" {
		t.Fatalf("min_cases=1 时 tiny 应参与并胜出: %+v", dec1.Selected)
	}
}

// TestRouteMinCasesGate_FallbackWhenAllBelowThreshold 全部候选样本数都低于
// min_cases 时必须回落默认候选（首位）且 HasHistory=false——1 个样本的 bot
// 不得被当作「有历史」选中（#379 的回落与解释面口径）。
func TestRouteMinCasesGate_FallbackWhenAllBelowThreshold(t *testing.T) {
	cands := []Candidate{{Bot: "heavy"}, {Bot: "cheap"}}
	stats := []Stats{
		{Bot: "heavy", Cases: 1, VerdictAccuracy: 0.99, FPRate: 0, AvgCostUSD: 1.0},
		{Bot: "cheap", Cases: 2, VerdictAccuracy: 0.80, FPRate: 0.20, AvgCostUSD: 0.1},
	}
	cfg := DefaultRouteConfig()
	cfg.MinCases = 5
	dec := RouteWithRisk(cands, stats, cfg, RiskHigh)
	if !dec.Fallback {
		t.Fatalf("全部候选样本数 < min_cases=5 应回落默认候选: %+v", dec)
	}
	if dec.Selected.Bot != "heavy" {
		t.Fatalf("回落应选候选首位 heavy: %+v", dec.Selected)
	}
	if strings.Contains(dec.Reason, "策略选择") || !strings.Contains(dec.Reason, "无历史") {
		t.Fatalf("回落原因应写无历史统计: %q", dec.Reason)
	}
	for _, rc := range dec.Ranked {
		if rc.HasHistory || rc.Eligible {
			t.Fatalf("样本数不足的候选应 HasHistory=false 且不可用: %+v", rc)
		}
		if !strings.Contains(rc.Excluded, "样本数") {
			t.Fatalf("排除原因应含样本数: %+v", rc)
		}
	}
	// 门限降回 1 后恢复按分数选优（heavy 1 样本胜出且不再回落）。
	cfg.MinCases = 1
	dec1 := RouteWithRisk(cands, stats, cfg, RiskHigh)
	if dec1.Fallback || dec1.Selected.Bot != "heavy" {
		t.Fatalf("min_cases=1 时应按策略选优: fallback=%v selected=%s", dec1.Fallback, dec1.Selected.Bot)
	}
	for _, rc := range dec1.Ranked {
		if rc.Candidate.Bot == "heavy" && !rc.HasHistory {
			t.Fatalf("min_cases=1 时 heavy 应有历史: %+v", rc)
		}
	}
}
