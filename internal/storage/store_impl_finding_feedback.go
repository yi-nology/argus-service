// store_impl_finding_feedback.go —— FindingFeedback 持久化包级实现（转发壳见
// finding_feedback.go）。写路径在 withWrite 事务内先查后写，唯一键冲突时回退
// 更新（多副本并发安全）；所有查询由 tenant callback 自动注入租户谓词。

package storage

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/yi-nology/argus/internal/tenant"
)

func upsertFindingFeedback(s *Store, ctx context.Context, fb *FindingFeedback) error {
	if fb == nil {
		return fmt.Errorf("storage: FindingFeedback 为 nil")
	}
	trim := func(v string) string { return strings.TrimSpace(v) }
	fb.Platform = trim(fb.Platform)
	fb.Owner = trim(fb.Owner)
	fb.Repo = trim(fb.Repo)
	fb.Number = trim(fb.Number)
	fb.TaskID = trim(fb.TaskID)
	fb.FindingFP = trim(fb.FindingFP)
	fb.Bot = trim(fb.Bot)
	fb.Harness = trim(fb.Harness)
	fb.Label = trim(fb.Label)
	fb.Note = trim(fb.Note)
	fb.Annotator = trim(fb.Annotator)
	if fb.Platform == "" || fb.Owner == "" || fb.Repo == "" || fb.FindingFP == "" || fb.Label == "" {
		return fmt.Errorf("storage: feedback 缺少 platform/owner/repo/finding_fp/label")
	}
	now := time.Now()
	return s.withWrite(func() error {
		var existing FindingFeedback
		err := s.db.WithContext(ctx).
			Where("platform = ? AND owner = ? AND repo = ? AND finding_fp = ?",
				fb.Platform, fb.Owner, fb.Repo, fb.FindingFP).First(&existing).Error
		switch {
		case err == nil:
			updates := map[string]any{
				"number": fb.Number, "task_id": fb.TaskID, "bot": fb.Bot, "harness": fb.Harness,
				"label": fb.Label, "note": fb.Note, "annotator": fb.Annotator, "updated_at": now,
			}
			res := s.db.WithContext(ctx).Model(&FindingFeedback{}).Where("id = ?", existing.ID).Updates(updates)
			if res.Error != nil {
				return res.Error
			}
			fb.ID = existing.ID
			fb.TenantID = existing.TenantID
			fb.CreatedAt = existing.CreatedAt
			fb.UpdatedAt = now
			return nil
		case errors.Is(err, gorm.ErrRecordNotFound):
			if fb.ID == "" {
				fb.ID = NewFindingFeedbackID()
			}
			fb.CreatedAt = now
			fb.UpdatedAt = now
			if cerr := s.db.WithContext(ctx).Create(fb).Error; cerr != nil {
				if isDuplicateKeyErr(cerr) {
					// 并发首写竞争：回退为更新（另一请求已插入）。
					res := s.db.WithContext(ctx).Model(&FindingFeedback{}).
						Where("platform = ? AND owner = ? AND repo = ? AND finding_fp = ?",
							fb.Platform, fb.Owner, fb.Repo, fb.FindingFP).
						Updates(map[string]any{
							"number": fb.Number, "task_id": fb.TaskID, "bot": fb.Bot, "harness": fb.Harness,
							"label": fb.Label, "note": fb.Note, "annotator": fb.Annotator, "updated_at": now,
						})
					if res.Error != nil {
						return res.Error
					}
					// 回填既有行身份：此前只更新不重读，返回对象带着未持久化的本地 ID
					// （调用方按该 ID 删除/引用会 404）。
					var existing FindingFeedback
					if rerr := s.db.WithContext(ctx).
						Where("platform = ? AND owner = ? AND repo = ? AND finding_fp = ?",
							fb.Platform, fb.Owner, fb.Repo, fb.FindingFP).First(&existing).Error; rerr != nil {
						return rerr
					}
					fb.ID = existing.ID
					fb.TenantID = existing.TenantID
					fb.CreatedAt = existing.CreatedAt
					fb.UpdatedAt = now
					return nil
				}
				return cerr
			}
			return nil
		default:
			return err
		}
	})
}

func getFindingFeedback(s *Store, ctx context.Context, id string) (*FindingFeedback, error) {
	var fb FindingFeedback
	if err := s.db.WithContext(ctx).Where("id = ?", id).First(&fb).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &fb, nil
}

// applyFeedbackFilter 统一过滤谓词（列表/聚合共用）。
func applyFeedbackFilter(q *gorm.DB, f FeedbackFilter) *gorm.DB {
	if v := strings.TrimSpace(f.Platform); v != "" {
		q = q.Where("platform = ?", v)
	}
	if v := strings.TrimSpace(f.Owner); v != "" {
		q = q.Where("owner = ?", v)
	}
	if v := strings.TrimSpace(f.Repo); v != "" {
		q = q.Where("repo = ?", v)
	}
	if v := strings.TrimSpace(f.Label); v != "" {
		q = q.Where("label = ?", v)
	}
	if v := strings.TrimSpace(f.Bot); v != "" {
		q = q.Where("bot = ?", v)
	}
	if v := strings.TrimSpace(f.Harness); v != "" {
		q = q.Where("harness = ?", v)
	}
	return q
}

func listFindingFeedback(s *Store, ctx context.Context, f FeedbackFilter) ([]FindingFeedback, error) {
	q := applyFeedbackFilter(s.db.WithContext(ctx).Model(&FindingFeedback{}), f)
	limit := listPage50Max200Fallback.NormalizeLimit(f.Limit)
	var rows []FindingFeedback
	if err := q.Order("updated_at DESC, id ASC").Limit(limit).Find(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

func deleteFindingFeedback(s *Store, ctx context.Context, id string) (bool, error) {
	var deleted bool
	err := s.withWrite(func() error {
		res := s.db.WithContext(ctx).Where("id = ?", id).Delete(&FindingFeedback{})
		if res.Error != nil {
			return res.Error
		}
		deleted = res.RowsAffected > 0
		return nil
	})
	return deleted, err
}

func summarizeFindingFeedback(s *Store, ctx context.Context, f FeedbackFilter) ([]FeedbackSummaryRow, error) {
	q := applyFeedbackFilter(s.db.WithContext(ctx).Model(&FindingFeedback{}), f)
	// Scan + Group 形态下 GORM 租户回调不保证注入谓词，显式 Scoped 收口（逃生门仍生效）。
	q = tenant.Scoped(ctx)(q)
	q = q.Select("bot, harness, label, COUNT(*) AS count").Group("bot, harness, label").
		Order("bot ASC, harness ASC, label ASC")
	rows := make([]FeedbackSummaryRow, 0, 8)
	if err := q.Scan(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}
