// store_learns_impl.go —— store_learns.go 转发壳的包级实现（G5 学习环透明面）。
// 与 store_impl_patterns.go 同形：包级函数持实现，*Store 只转发（god object
// 判据：转发壳不计实质方法数）。

package storage

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"time"

	"github.com/yi-nology/argus/internal/learning"
)

// listLearnings 的包级实现。确定性排序：last_seen_at 降序（最近活跃在前），
// 同刻按 id 升序——清单分页/对账都要求行序可复算。
func listLearnings(s *Store, ctx context.Context, f LearningsFilter) ([]LearningEntry, error) {
	q := s.db.WithContext(ctx).Model(&PatternSignal{})
	if f.Platform != "" {
		q = q.Where("platform = ?", f.Platform)
	}
	if f.Owner != "" {
		q = q.Where("owner = ?", f.Owner)
	}
	if f.Repo != "" {
		q = q.Where("repo = ?", f.Repo)
	}
	if f.ReviewState != "" {
		if f.ReviewState == learning.ReviewPending {
			// pending 过滤含历史零值行：列 default 'pending'，旧数据回填前
			// 可能是 ''——语义同「未裁定」（learning.Consumable 同口径）。
			q = q.Where("review_state IN ?", []string{learning.ReviewPending, ""})
		} else {
			q = q.Where("review_state = ?", f.ReviewState)
		}
	}
	var rows []PatternSignal
	if err := q.Order("last_seen_at DESC, id ASC").Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]LearningEntry, 0, len(rows))
	for i := range rows {
		if f.Limit > 0 && len(out) >= f.Limit {
			break
		}
		out = append(out, learningEntryOf(&rows[i]))
	}
	return out, nil
}

// findLearningRows 定位目标行（G5 明细/写回共用）：仓库坐标 + pattern_key，
// plugin 可选。pattern_key 派生含 plugin 分量（sha256(plugin\x00norm(comment))
// 前 16 hex），仓内同键理论唯一——跨 plugin 同键只可能是 64bit 哈希碰撞；
// 碰撞面按 id 升序取序（明细取首行、写回全收，键语义「该模式」完整覆盖）。
func findLearningRows(s *Store, ctx context.Context, platform, owner, repo, plugin, key string) ([]PatternSignal, error) {
	q := s.db.WithContext(ctx).
		Where("platform = ? AND owner = ? AND repo = ? AND pattern_key = ?",
			platform, owner, repo, key)
	if plugin != "" {
		q = q.Where("plugin = ?", plugin)
	}
	var rows []PatternSignal
	if err := q.Order("id").Find(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

// getLearning 的包级实现。未命中返回 (nil, nil)（调用方映射 404，与
// getPattern 同形）。
func getLearning(s *Store, ctx context.Context, platform, owner, repo, plugin, key string) (*LearningEntry, error) {
	rows, err := findLearningRows(s, ctx, platform, owner, repo, plugin, key)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, nil
	}
	e := learningEntryOf(&rows[0])
	return &e, nil
}

// setLearningReview 的包级实现（审批写回）。计数列不动（记账面/信任面正交，
// 见 store_learns.go）；updated_at 随写刷新。返回命中行数。
func setLearningReview(s *Store, ctx context.Context, platform, owner, repo, plugin, key,
	state, note, reviewedBy string, at time.Time) (int64, error) {
	q := s.db.WithContext(ctx).Model(&PatternSignal{}).
		Where("platform = ? AND owner = ? AND repo = ? AND pattern_key = ?",
			platform, owner, repo, key)
	if plugin != "" {
		q = q.Where("plugin = ?", plugin)
	}
	var affected int64
	err := s.withWrite(func() error {
		res := q.Updates(map[string]any{
			"review_state": state,
			"review_note":  note,
			"reviewed_by":  reviewedBy,
			"reviewed_at":  at,
			"updated_at":   at,
		})
		affected = res.RowsAffected
		return res.Error
	})
	return affected, err
}

// listLearningProvenance 的包级实现（溯源反查）。局限见接口注释：prints 表
// 无 pattern_key 列，键匹配在内存复算；plugin 预过滤只在非 "unknown" 时下推
// （bumpPattern 把空 plugin 归一成 "unknown"，prints.Plugin 列是原始值——
// 预过滤会漏掉空值行，宁可多扫）。
func listLearningProvenance(s *Store, ctx context.Context, platform, owner, repo, plugin, key string,
	limit int) ([]LearningProvenance, error) {
	q := s.db.WithContext(ctx).Model(&FindingPrint{}).
		Where("platform = ? AND owner = ? AND repo = ?", platform, owner, repo)
	if plugin != "" && plugin != "unknown" {
		q = q.Where("plugin = ?", plugin)
	}
	var rows []FindingPrint
	if err := q.Order("first_seen_at, id").Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]LearningProvenance, 0, 8)
	for i := range rows {
		// 键复算口径与 bumpPattern 一致：空 plugin 归一 "unknown"，评语用
		// prints 入库原文（v3.9.1：人工反馈必须用行内原始 comment 记账）。
		pname := rows[i].Plugin
		if pname == "" {
			pname = "unknown"
		}
		if learning.PatternKey(pname, rows[i].Comment) != key {
			continue
		}
		out = append(out, LearningProvenance{
			Number: rows[i].Number, File: rows[i].File, Line: rows[i].Line,
			Sample:      learning.PatternSample(rows[i].Comment),
			FirstSeenAt: rows[i].FirstSeenAt, LastSeenAt: rows[i].LastSeenAt,
		})
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out, nil
}

// listLowConfidenceReviews 的包级实现：listLowConfidencePatterns 同口径
// （样本量下限 + 置信度上限 + 确定性排序），投影带审阅列。**不过滤审阅态**——
// 消费过滤是策略，住在 learning.FilterConsumable（单源），存储只如实读侧。
func listLowConfidenceReviews(s *Store, ctx context.Context, platform, owner, repo string,
	minSamples int, maxConfidence float64, limit int) ([]learning.ReviewedPatternState, error) {
	var rows []PatternSignal
	err := s.db.WithContext(ctx).
		Where("platform = ? AND owner = ? AND repo = ? AND (posted + regret + suppress) >= ?",
			platform, owner, repo, minSamples).
		Find(&rows).Error
	if err != nil {
		return nil, err
	}
	out := make([]learning.ReviewedPatternState, 0, len(rows))
	for i := range rows {
		e := learningEntryOf(&rows[i])
		if e.Confidence >= maxConfidence {
			continue
		}
		out = append(out, e.ReviewedPatternState)
	}
	sortReviewedByConfidence(out)
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// sortReviewedByConfidence 确定性排序：置信度升序，同分按 pattern 键
// （与 listLowConfidencePatterns 同口径——两入口的行序契约一致）。
func sortReviewedByConfidence(out []learning.ReviewedPatternState) {
	slices.SortFunc(out, func(a, b learning.ReviewedPatternState) int {
		if c := cmp.Compare(a.Confidence, b.Confidence); c != 0 {
			return c
		}
		return strings.Compare(a.Pattern, b.Pattern)
	})
}

// 编译期：*Store 实现 learning.ReviewedPatternStore（G5 消费扩展口）。
var _ learning.ReviewedPatternStore = (*Store)(nil)
