// store_learns.go —— G5 学习环透明面存储读侧 + 审批写回（转发壳；实现在
// store_learns_impl.go）。与 patterns.go 同形：*Store 方法只做转发（god
// object 判据按实质方法数算，转发壳不计），实现下沉包级函数。
//
// 职责边界：本文件只加读侧/审批写回，不动学习环算法（PatternKey/Confidence/
// 记账 bumpPattern 族在 patterns.go / store_impl_patterns.go，原样）。
package storage

import (
	"context"
	"time"

	"github.com/yi-nology/argus/internal/learning"
)

// LearningsFilter learnings 读侧过滤（G5）：仓库坐标段 + 审阅态。
// 坐标段空 = 不过滤该段；租户谓词由 ctx 的 gorm scope 收口（与既有
// pattern 查询同口径）。
type LearningsFilter struct {
	Platform    string
	Owner       string
	Repo        string
	ReviewState string // learning.ReviewPending/Approved/Rejected；空 = 全部
	Limit       int    // 0 = 缺省（服务层钳制）
}

// LearningEntry learnings 读侧条目：仓库坐标 + 模式信任历史 + 审阅维度。
// 坐标随行带回的原因：GET /learnings 支持跨仓清单（按仓过滤是可选项），
// 前端渲染需要归属。
type LearningEntry struct {
	learning.ReviewedPatternState
	Platform    string
	Owner       string
	Repo        string
	ID          uint // pattern_signals 行 ID（dream 去重同源；调试用）
	FirstSeenAt time.Time
	LastSeenAt  time.Time
}

// LearningProvenance 溯源样本（G5）：从 finding_prints 反查「首次/最近出现的
// PR、文件、原文样本」。best-effort——见 ListLearningProvenance 的局限注释。
type LearningProvenance struct {
	Number      string // PR/MR 编号（finding_prints.number）
	File        string
	Line        int
	Sample      string // prints.comment 原文（入库样本）
	FirstSeenAt time.Time
	LastSeenAt  time.Time
}

// ListLearnings 学习环透明面清单（G5）：按仓库坐标段 / review_state 过滤，
// 确定性排序（last_seen_at 降序，同刻按 id）。
func (s *Store) ListLearnings(ctx context.Context, f LearningsFilter) ([]LearningEntry, error) {
	return listLearnings(s, ctx, f)
}

// GetLearning 单条明细（G5）：仓库坐标 + pattern_key 定位；plugin 可选
// （pattern_key 派生含 plugin 分量，仓内同键理论唯一，见 impl 注释）。
func (s *Store) GetLearning(ctx context.Context, platform, owner, repo, plugin, key string) (*LearningEntry, error) {
	return getLearning(s, ctx, platform, owner, repo, plugin, key)
}

// SetLearningReview 审批写回（G5）：approved|rejected + 备注 + 裁定人。
// 返回命中的行数（0 = 不存在）。写回不改计数列（posted/regret/suppress 是
// 记账面，审阅是信任面，两者正交——回滚=再裁一次，不动账）。
func (s *Store) SetLearningReview(ctx context.Context, platform, owner, repo, plugin, key,
	state, note, reviewedBy string, at time.Time) (int64, error) {
	return setLearningReview(s, ctx, platform, owner, repo, plugin, key, state, note, reviewedBy, at)
}

// ListLearningProvenance 溯源反查（G5）：finding_prints → 模式键匹配的样本行。
// 局限（读侧边界，不是缺陷）：prints 表没有 pattern_key 列（指纹与模式键
// 不同源：fp=File+comment+Line，模式键=plugin+normalize(comment)），SQL 无法
// 预过滤，只能拉本仓意见行后内存复算键（O(仓内意见数)）；样本与记账时刻的
// 评语必须同源（v3.9.1 键失配教训），prints.comment 是入库原文故可复算。
func (s *Store) ListLearningProvenance(ctx context.Context, platform, owner, repo, plugin, key string,
	limit int) ([]LearningProvenance, error) {
	return listLearningProvenance(s, ctx, platform, owner, repo, plugin, key, limit)
}

// ListLowConfidenceReviews ListLowConfidencePatterns 的同口径审阅增强版
// （样本量/置信度阈值/确定性排序一致），带审阅列。消费侧用
// learning.FilterConsumable 过滤（rejected 不再参与降噪）。
func (s *Store) ListLowConfidenceReviews(ctx context.Context, platform, owner, repo string,
	minSamples int, maxConfidence float64, limit int) ([]learning.ReviewedPatternState, error) {
	return listLowConfidenceReviews(s, ctx, platform, owner, repo, minSamples, maxConfidence, limit)
}

// learningEntryOf 行 → 读侧条目投影（复用既有 project() 置信度/样本量算法，
// 不重复实现数学）。空审阅态按 pending 归一展示（列 default 'pending'，历史
// 回填前的零值即「未裁定」，与 learning.Consumable 同口径）。
func learningEntryOf(p *PatternSignal) LearningEntry {
	st := p.project()
	state := p.ReviewState
	if state == "" {
		state = learning.ReviewPending
	}
	return LearningEntry{
		ReviewedPatternState: learning.ReviewedPatternState{
			PatternState: st,
			ReviewState:  state,
			ReviewNote:   p.ReviewNote,
			ReviewedBy:   p.ReviewedBy,
			ReviewedAt:   derefTime(p.ReviewedAt), // 未裁定 = NULL → 零值，投影面统一用 time.Time
		},
		Platform:    p.Platform,
		Owner:       p.Owner,
		Repo:        p.Repo,
		ID:          p.ID,
		FirstSeenAt: p.FirstSeenAt,
		LastSeenAt:  p.LastSeenAt,
	}
}

// derefTime 可空时间 → 值类型（未裁定 = 零值）。投影面统一 time.Time，
// 存储面才用指针（MySQL 不能收 0000-00-00）。
func derefTime(t *time.Time) time.Time {
	if t == nil {
		return time.Time{}
	}
	return *t
}
