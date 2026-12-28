package reviewintel

import "strings"

// lookupStats 按候选聚合匹配统计（bot 必配；harness/model 非空时收窄；按 cases 加权）。
func lookupStats(c Candidate, stats []Stats) (Stats, bool) {
	bot := strings.TrimSpace(c.Bot)
	harness := strings.TrimSpace(c.Harness)
	model := strings.TrimSpace(c.Model)
	var agg Stats
	var total float64
	var costW, latW float64
	for _, s := range stats {
		if s.Cases <= 0 {
			continue
		}
		if bot != "" && !strings.EqualFold(strings.TrimSpace(s.Bot), bot) {
			continue
		}
		if harness != "" && strings.TrimSpace(s.Harness) != "" && !strings.EqualFold(strings.TrimSpace(s.Harness), harness) {
			continue
		}
		if model != "" && strings.TrimSpace(s.Model) != "" && !strings.EqualFold(strings.TrimSpace(s.Model), model) {
			continue
		}
		w := float64(s.Cases)
		agg.Bot = s.Bot
		agg.Harness = s.Harness
		agg.Model = s.Model
		agg.Cases += s.Cases
		agg.VerdictAccuracy += s.VerdictAccuracy * w
		agg.Precision += s.Precision * w
		agg.Recall += s.Recall * w
		agg.F1 += s.F1 * w
		agg.FPRate += s.FPRate * w
		agg.FeedbackTruePos += s.FeedbackTruePos
		agg.FeedbackFalsePos += s.FeedbackFalsePos
		costW += s.AvgCostUSD * w
		latW += s.AvgLatencyMS * w
		total += w
	}
	if total == 0 {
		return Stats{}, false
	}
	agg.VerdictAccuracy /= total
	agg.Precision /= total
	agg.Recall /= total
	agg.F1 /= total
	agg.FPRate /= total
	agg.AvgCostUSD = costW / total
	agg.AvgLatencyMS = latW / total
	return agg, true
}

func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}
