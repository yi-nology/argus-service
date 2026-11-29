// review.go —— G5 学习环透明面：审阅状态词表 + 只读投影 + 降噪消费过滤。
//
// 为什么在本包：learning 是纯叶子域（模式键/置信度/投影单源），审阅维度是
// PatternSignal 新增的信任面列（storage/patterns.go），词表与「什么可被降噪
// 消费」的判定必须单源——storage（读侧投影）与 dispatch/runner（降噪消费）
// 都引用这里，禁止各包手抄裸字面量（harness-word-table-handcopy 纪律）。
//
// 不动算法：PatternKey/Confidence/PatternState/Config 等学习环算法面在
// learning.go 与 reportutil，本文件只加「读侧/投影」，不改任何既有计算。
package learning

import (
	"context"
	"time"
)

// 审阅状态词表（G5）：PatternSignal.ReviewState 列的取值闭集。
//   - ReviewPending  自动学到、未裁定（默认）——继续参与降噪（自动学习不停）；
//   - ReviewApproved 管理员确认采纳——继续参与降噪；
//   - ReviewRejected 管理员否决——**不再参与降噪**（可回滚：重新裁决即可）。
//
// 常量化而非裸字面量：本仓词表门禁（word_tables）要求判定取值有名字。
const (
	ReviewPending  = "pending"
	ReviewApproved = "approved"
	ReviewRejected = "rejected"
)

// ReviewStateValid 审阅目标态合法判定（写侧只接受 approved|rejected：
// pending 是自动学习的初始态，不作为人工裁决目标——回到 pending 语义上
// 等于「撤裁决」，本期不做，回滚 = 再裁一次相反方向）。
func ReviewStateValid(state string) bool {
	return state == ReviewApproved || state == ReviewRejected
}

// Consumable 判定某审阅状态是否可参与降噪消费（HardFloor 丢弃 / SoftFloor
// 标注 / R4 注入）。只消费 approved|pending；rejected 显式否决后学习环不再
// 据此降噪（G5 「可回滚」的生效面）。空串按 pending 处理——pattern_signals
// 的 review_state 列 default 'pending'，历史行回填前的零值即「未裁定」。
//
// 影响面（接线方必读）：把 rejected 挡出消费面意味着「同型意见不再被历史
// 误报率压低/丢弃」——否决一条模式后，后续同键意见会重新以全量置信度参与
// 报告，这是预期语义（管理员否决 = 判定该模式不该学），非回归。
func Consumable(reviewState string) bool {
	switch reviewState {
	case ReviewRejected:
		return false
	case ReviewPending, ReviewApproved, "":
		return true
	}
	// 未知态保守可消费：否决必须显式（丢消费 = 静默失声，宁可多报）。
	return true
}

// ReviewedPatternState 模式信任历史 + 审阅维度（G5 读侧投影）。
// PatternState 是既有学习环投影（消费方 Merger/Runner 直接吃），本类型
// 只追加审阅列，不改 PatternState 本身（39+ 既有消费方零改动）。
type ReviewedPatternState struct {
	PatternState
	ReviewState string // ReviewPending | ReviewApproved | ReviewRejected
	ReviewNote  string
	ReviewedBy  string
	ReviewedAt  time.Time
}

// FilterConsumable 降噪消费过滤投影（G5 接线面）：只保留 approved/pending
// 的条目并投影回 PatternState（既有消费面入参形态不变）。
//
// 接线点（调用方各自在取数后过本函数，不改算法内部）：
//   - internal/dispatch/merger_learning.go  lowIdx 构造（HardFloor 丢弃/SoftFloor 标注）；
//   - internal/dispatch/merger_annotate.go  低置信标注取数；
//   - internal/runner/runner_impl_report.go R4 注入取数。
//
// 取数侧换用 storage.ListLowConfidenceReviews（ListLowConfidencePatterns 的
// 同口径审阅增强版），再交本函数过滤——两步分开的原因：取数是存储读侧、
// 过滤是消费策略，策略只住在本包（单源）。
func FilterConsumable(in []ReviewedPatternState) []PatternState {
	out := make([]PatternState, 0, len(in))
	for _, p := range in {
		if !Consumable(p.ReviewState) {
			continue
		}
		out = append(out, p.PatternState)
	}
	return out
}

// ReviewedPatternStore G5 消费侧扩展接口（domain.PatternStore 之外的审阅维
// 度读侧）。刻意不改 domain——domain 是既有接口面，新口独立声明，接线方
// 按需断言（*storage.Store 已实现）。
type ReviewedPatternStore interface {
	// ListLowConfidenceReviews ListLowConfidencePatterns 同口径（样本量/置信度
	// 阈值/确定性排序）+ 审阅列；不过滤审阅态——消费过滤走 FilterConsumable。
	ListLowConfidenceReviews(ctx context.Context, platform, owner, repo string,
		minSamples int, maxConfidence float64, limit int) ([]ReviewedPatternState, error)
}
