package reviewflow

import "slices"

// step.mode 词表。
const (
	ModeReview      = "review"
	ModeCrossReview = "cross_review"
)

// impact risk 词表（V13-c 条件路由用；V13-a 仅校验/存储）。
const (
	RiskLow    = "low"
	RiskMedium = "medium"
	RiskHigh   = "high"
)

// 平台事件词表（与 internal/bot.event 词表同源）。
const (
	EventCROpened       = "cr.opened"
	EventCRSynchronize  = "cr.synchronize"
	EventCRSynchronized = "cr.synchronized"
	EventCRReopened     = "cr.reopened"
)

// 条件组合模式（when.match）：all（缺省）= 类型间 AND；any = 任一类型命中。
// 同类型内多个值恒为 OR（与 bot triggers 一致）。
const (
	MatchAll = "all"
	MatchAny = "any"
)

// ModeKeys 模式词表（有序）。
func ModeKeys() []string { return []string{ModeReview, ModeCrossReview} }

// IsValidMode 模式校验。
func IsValidMode(m string) bool { return slices.Contains(ModeKeys(), m) }

// EffectiveMode 生效模式（空/非法回落 review；非法值已被 Validate 拒绝）。
func (s Step) EffectiveMode() string {
	if IsValidMode(s.Mode) {
		return s.Mode
	}
	return ModeReview
}

// RiskKeys 风险词表（低→高）。
func RiskKeys() []string { return []string{RiskLow, RiskMedium, RiskHigh} }

// IsValidRisk 风险词表校验。
func IsValidRisk(r string) bool { return slices.Contains(RiskKeys(), r) }

// EventKeys 事件词表（有序）。
func EventKeys() []string {
	return []string{EventCROpened, EventCRSynchronize, EventCRSynchronized, EventCRReopened}
}

// IsValidEvent 事件词表校验。
func IsValidEvent(e string) bool { return slices.Contains(EventKeys(), e) }

// MatchKeys 条件组合模式词表（有序）。
func MatchKeys() []string { return []string{MatchAll, MatchAny} }

// IsValidMatch 条件组合模式校验。
func IsValidMatch(m string) bool { return slices.Contains(MatchKeys(), m) }

// EffectiveMatch 生效组合模式（空/非法回落 all，保持存量 AND 语义）。
func (w When) EffectiveMatch() string {
	if IsValidMatch(w.Match) {
		return w.Match
	}
	return MatchAll
}

// RiskRank 风险等级序（0=low，1=medium，2=high；非法=-1）。
func RiskRank(r string) int {
	switch r {
	case RiskLow:
		return 0
	case RiskMedium:
		return 1
	case RiskHigh:
		return 2
	}
	return -1
}
