package reviewintel

import (
	"fmt"
	"slices"
	"strings"
)

// RiskLow/RiskMedium/RiskHigh 与 reviewflow 影响面风险词表同字面量（本包不
// import reviewflow，保持纯计算层零配置依赖）。
const (
	RiskLow    = "low"
	RiskMedium = "medium"
	RiskHigh   = "high"
)

// Stats 历史统计输入（bot/harness/model 维度；来自 benchmark 报告 + 线上反馈聚合）。
type Stats struct {
	Bot              string  `json:"bot"`
	Harness          string  `json:"harness,omitempty"`
	Model            string  `json:"model,omitempty"`
	Cases            int     `json:"cases"`
	VerdictAccuracy  float64 `json:"verdict_accuracy"`
	Precision        float64 `json:"precision"`
	Recall           float64 `json:"recall"`
	F1               float64 `json:"f1"`
	FPRate           float64 `json:"fp_rate"`
	AvgCostUSD       float64 `json:"avg_cost_usd"`
	AvgLatencyMS     float64 `json:"avg_latency_ms"`
	FeedbackTruePos  int     `json:"feedback_true_positive"`
	FeedbackFalsePos int     `json:"feedback_false_positive"`
}

// StatsFromReport 从 benchmark 报告提取 Bot 维度统计（报告缺失/空返回 nil）。
func StatsFromReport(rep *Report) []Stats {
	if rep == nil || len(rep.Bots) == 0 {
		return nil
	}
	out := make([]Stats, 0, len(rep.Bots))
	for _, b := range rep.Bots {
		out = append(out, Stats{
			Bot: b.Bot, Harness: b.Harness, Model: b.Model, Cases: b.Cases,
			VerdictAccuracy: b.VerdictAccuracy, Precision: b.Precision, Recall: b.Recall,
			F1: b.F1, FPRate: b.FPRate, AvgCostUSD: b.AvgCostUSD, AvgLatencyMS: b.AvgLatencyMS,
			FeedbackTruePos: b.FeedbackTruePos, FeedbackFalsePos: b.FeedbackFalsePos,
		})
	}
	return out
}

// MergeFeedbackCounts 把线上反馈聚合行合入统计（label true_positive/false_positive；
// 其余标签忽略）。匹配 bot，可选 harness/model 收窄（统计侧为空不构成不匹配）。
// 返回新切片，不修改入参。
func MergeFeedbackCounts(stats []Stats, counts []FeedbackCount) []Stats {
	out := slices.Clone(stats)
	for i := range out {
		for _, c := range counts {
			if !strings.EqualFold(strings.TrimSpace(c.Bot), strings.TrimSpace(out[i].Bot)) {
				continue
			}
			if h := strings.TrimSpace(c.Harness); h != "" && strings.TrimSpace(out[i].Harness) != "" &&
				!strings.EqualFold(h, out[i].Harness) {
				continue
			}
			switch strings.TrimSpace(c.Label) {
			case LabelTruePositive:
				out[i].FeedbackTruePos += c.Count
			case LabelFalsePositive:
				out[i].FeedbackFalsePos += c.Count
			}
		}
	}
	return out
}

// RouteWeights 路由评分权重（非负；归一化后参与加权）。
type RouteWeights struct {
	Accuracy      float64 `json:"accuracy"`
	FalsePositive float64 `json:"false_positive"`
	Cost          float64 `json:"cost"`
	Latency       float64 `json:"latency"`
}

func (w RouteWeights) sum() float64 { return w.Accuracy + w.FalsePositive + w.Cost + w.Latency }

// DefaultWeights 缺省权重：质量优先（准确率 0.55 + 误报 0.30），成本/时延轻量参与。
func DefaultWeights() RouteWeights {
	return RouteWeights{Accuracy: 0.55, FalsePositive: 0.30, Cost: 0.10, Latency: 0.05}
}

// RouteConfig 风险路由策略配置（可配置；零值经 normalize 落缺省权重）。
type RouteConfig struct {
	// Weights 基础权重。
	Weights RouteWeights `json:"weights,omitempty"`
	// RiskWeights 风险档覆盖（low/medium/high）；未配置的档用 Weights。
	// 缺省：high 偏向准确率/误报，low 偏向成本/时延（控制低风险审查成本）。
	RiskWeights map[string]RouteWeights `json:"risk_weights,omitempty"`
	// MaxCostUSD >0 时过滤平均成本高于上限的候选。
	MaxCostUSD float64 `json:"max_cost_usd,omitempty"`
	// MinAccuracy >0 时过滤 verdict 准确率低于下限的候选。
	MinAccuracy float64 `json:"min_accuracy,omitempty"`
	// MinCases 历史样本数下限（<1 归一为 1）。
	MinCases int `json:"min_cases,omitempty"`
	// FeedbackWeight 人工反馈误报率混入 FP 分量的权重 [0,1]（0=不混入）。
	FeedbackWeight float64 `json:"feedback_weight,omitempty"`
}

// DefaultRouteConfig 缺省策略（向后兼容基线；风险档只调权重不改变回退语义）。
func DefaultRouteConfig() RouteConfig {
	return RouteConfig{
		Weights: DefaultWeights(),
		RiskWeights: map[string]RouteWeights{
			RiskLow:  {Accuracy: 0.35, FalsePositive: 0.25, Cost: 0.25, Latency: 0.15},
			RiskHigh: {Accuracy: 0.65, FalsePositive: 0.30, Cost: 0.03, Latency: 0.02},
		},
		MinCases:       1,
		FeedbackWeight: 0.5,
	}
}

// normalize 补齐零值（缺省权重/最小样本数 1），权重负值夹 0。
func (c RouteConfig) normalize() RouteConfig {
	if c.Weights.sum() <= 0 {
		c.Weights = DefaultWeights()
	}
	if c.MinCases < 1 {
		c.MinCases = 1
	}
	if c.FeedbackWeight < 0 {
		c.FeedbackWeight = 0
	}
	if c.FeedbackWeight > 1 {
		c.FeedbackWeight = 1
	}
	return c
}

// EffectiveWeights 生效权重：风险档覆盖优先，否则基础权重；全零回落缺省。
func EffectiveWeights(cfg RouteConfig, risk string) RouteWeights {
	cfg = cfg.normalize()
	if w, ok := cfg.RiskWeights[strings.ToLower(strings.TrimSpace(risk))]; ok && w.sum() > 0 {
		return clampWeights(w)
	}
	return clampWeights(cfg.Weights)
}

func clampWeights(w RouteWeights) RouteWeights {
	if w.Accuracy < 0 {
		w.Accuracy = 0
	}
	if w.FalsePositive < 0 {
		w.FalsePositive = 0
	}
	if w.Cost < 0 {
		w.Cost = 0
	}
	if w.Latency < 0 {
		w.Latency = 0
	}
	if w.sum() <= 0 {
		return DefaultWeights()
	}
	return w
}

// Candidate 路由候选（至少 Bot；可选 Harness/Model 收窄统计匹配）。
type Candidate struct {
	Bot     string `json:"bot"`
	Harness string `json:"harness,omitempty"`
	Model   string `json:"model,omitempty"`
}

// RankedCandidate 解释面：单候选得分/分量/过滤原因。
type RankedCandidate struct {
	Candidate        Candidate `json:"candidate"`
	Eligible         bool      `json:"eligible"`
	Excluded         string    `json:"excluded,omitempty"`
	HasHistory       bool      `json:"has_history"`
	Score            float64   `json:"score"`
	Accuracy         float64   `json:"accuracy"`
	FalsePositive    float64   `json:"false_positive_rate"`
	CostComponent    float64   `json:"cost_component"`
	LatencyComponent float64   `json:"latency_component"`
	Stats            Stats     `json:"stats"`
}

// Decision 路由结论（可解释：选中候选 + 是否回退 + 原因 + 排序明细 + 生效权重）。
type Decision struct {
	Selected Candidate         `json:"selected"`
	Fallback bool              `json:"fallback"`
	Reason   string            `json:"reason"`
	Score    float64           `json:"score"`
	Risk     string            `json:"risk,omitempty"`
	Weights  RouteWeights      `json:"weights"`
	Ranked   []RankedCandidate `json:"ranked"`
}

// Route 确定性风险路由选择策略：
//   - 无任何候选可用历史（cases < min_cases）或全部被阈值过滤 → 回落候选首位（默认），
//     fallback=true，保持向后兼容；
//   - 有历史时按生效权重（风险档可覆盖）计算加权分：准确率/误报净化/成本/时延，
//     同分保持候选输入顺序（确定性）；
//   - 不修改入参，便于并发调用。
func Route(candidates []Candidate, stats []Stats, cfg RouteConfig) Decision {
	cfg = cfg.normalize()
	risk := ""
	// risk 由调用方经 cfg.RiskWeights 映射前已决定；Route 本身以候选集为输入，
	// 风险档生效权重由 EffectiveWeights(cfg, risk) 调用方预置到 cfg.Weights 或
	// 通过 RouteWithRisk 传入——见下方 RouteWithRisk（Route 等价 risk=""）。
	return routeWithRisk(candidates, stats, cfg, risk)
}

// RouteWithRisk 同 Route，附带影响面风险等级（low|medium|high）用于选生效权重。
func RouteWithRisk(candidates []Candidate, stats []Stats, cfg RouteConfig, risk string) Decision {
	risk = strings.ToLower(strings.TrimSpace(risk))
	return routeWithRisk(candidates, stats, cfg, risk)
}

func routeWithRisk(candidates []Candidate, stats []Stats, cfg RouteConfig, risk string) Decision {
	cfg = cfg.normalize()
	weights := EffectiveWeights(cfg, risk)
	dec := Decision{Risk: risk, Weights: weights}
	// 去重候选（保留首次出现顺序 = 优先级/默认回落顺序）。
	uniq := make([]Candidate, 0, len(candidates))
	seen := map[string]bool{}
	for _, c := range candidates {
		if strings.TrimSpace(c.Bot) == "" {
			continue
		}
		key := c.Bot + "\x00" + c.Harness + "\x00" + c.Model
		if seen[key] {
			continue
		}
		seen[key] = true
		uniq = append(uniq, c)
	}
	if len(uniq) == 0 {
		dec.Reason = "无候选 Bot，维持既有默认行为"
		return dec
	}
	type eval struct {
		Candidate
		stats Stats
		has   bool
	}
	evals := make([]eval, len(uniq))
	minCost, minLatency := 0.0, 0.0
	anyHistory := false
	for i, c := range uniq {
		st, ok := lookupStats(c, stats)
		// min_cases 门限：聚合样本数不足 cfg.MinCases 视为无历史
		// （不参与选优，不污染 minCost/minLatency 基准）。
		if ok && st.Cases < cfg.MinCases {
			ok = false
		}
		evals[i] = eval{Candidate: c, stats: st, has: ok}
		if ok {
			anyHistory = true
			if st.AvgCostUSD > 0 && (minCost == 0 || st.AvgCostUSD < minCost) {
				minCost = st.AvgCostUSD
			}
			if st.AvgLatencyMS > 0 && (minLatency == 0 || st.AvgLatencyMS < minLatency) {
				minLatency = st.AvgLatencyMS
			}
		}
	}
	ranked := make([]RankedCandidate, len(uniq))
	for i, e := range evals {
		rc := RankedCandidate{Candidate: e.Candidate, HasHistory: e.has}
		if e.has {
			rc.Stats = e.stats
			rc.Accuracy = e.stats.VerdictAccuracy
			fp := e.stats.FPRate
			if fbTotal := e.stats.FeedbackTruePos + e.stats.FeedbackFalsePos; fbTotal > 0 && cfg.FeedbackWeight > 0 {
				feedbackFP := float64(e.stats.FeedbackFalsePos) / float64(fbTotal)
				fp = (1-cfg.FeedbackWeight)*fp + cfg.FeedbackWeight*feedbackFP
			}
			rc.FalsePositive = clamp01(fp)
			rc.CostComponent = 1
			if e.stats.AvgCostUSD > 0 && minCost > 0 {
				rc.CostComponent = clamp01(minCost / e.stats.AvgCostUSD)
			}
			rc.LatencyComponent = 1
			if e.stats.AvgLatencyMS > 0 && minLatency > 0 {
				rc.LatencyComponent = clamp01(minLatency / e.stats.AvgLatencyMS)
			}
			switch {
			case cfg.MaxCostUSD > 0 && e.stats.AvgCostUSD > cfg.MaxCostUSD:
				rc.Excluded = fmt.Sprintf("平均成本 $%.4f 超上限 $%.4f", e.stats.AvgCostUSD, cfg.MaxCostUSD)
			case cfg.MinAccuracy > 0 && e.stats.VerdictAccuracy < cfg.MinAccuracy:
				rc.Excluded = fmt.Sprintf("准确率 %.3f 低于下限 %.3f", e.stats.VerdictAccuracy, cfg.MinAccuracy)
			default:
				rc.Eligible = true
				sum := weights.sum()
				rc.Score = (weights.Accuracy*rc.Accuracy +
					weights.FalsePositive*(1-rc.FalsePositive) +
					weights.Cost*rc.CostComponent +
					weights.Latency*rc.LatencyComponent) / sum
			}
		} else {
			rc.Excluded = fmt.Sprintf("无历史统计（样本数 < %d）", cfg.MinCases)
		}
		ranked[i] = rc
	}
	// 排序：eligible 优先、分数降序、原始顺序升序（确定性 tie-break）。
	order := make([]int, len(ranked))
	for i := range order {
		order[i] = i
	}
	slices.SortStableFunc(order, func(a, b int) int {
		ra, rb := ranked[a], ranked[b]
		if ra.Eligible != rb.Eligible {
			if ra.Eligible {
				return -1
			}
			return 1
		}
		if ra.Score > rb.Score {
			return -1
		}
		if ra.Score < rb.Score {
			return 1
		}
		return 0
	})
	dec.Ranked = make([]RankedCandidate, 0, len(ranked))
	for _, idx := range order {
		dec.Ranked = append(dec.Ranked, ranked[idx])
	}
	if dec.Ranked[0].Eligible {
		winner := dec.Ranked[0]
		dec.Selected = winner.Candidate
		dec.Score = winner.Score
		dec.Reason = fmt.Sprintf("策略选择 %s（score=%.3f；accuracy=%.3f；fp=%.3f；cost=$%.4f；latency=%.1fms；risk=%s）",
			winner.Candidate.Bot, winner.Score, winner.Accuracy, winner.FalsePositive,
			winner.Stats.AvgCostUSD, winner.Stats.AvgLatencyMS, orDash(risk))
		return dec
	}
	// 无可用历史或全部被过滤：回落默认候选（候选首位），向后兼容。
	dec.Selected = uniq[0]
	dec.Fallback = true
	if anyHistory {
		dec.Reason = "候选均被策略阈值过滤，回落默认 Bot（候选首位）"
	} else {
		dec.Reason = "无历史统计，回落默认 Bot（候选首位）"
	}
	return dec
}
