// store_impl_reviewflow.go —— ReviewWorkflow 持久化包级实现（转发壳见
// store_reviewflow.go）。
package storage

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/yi-nology/argus/internal/bot"
)

func createReviewWorkflow(s *Store, ctx context.Context, wf *ReviewWorkflow) error {
	if wf == nil {
		return fmt.Errorf("storage: ReviewWorkflow 为 nil")
	}
	if wf.ID == "" {
		wf.ID = NewReviewWorkflowID()
	}
	now := time.Now()
	if wf.CreatedAt.IsZero() {
		wf.CreatedAt = now
	}
	wf.UpdatedAt = now
	err := s.withWrite(func() error {
		return s.db.WithContext(ctx).Create(wf).Error
	})
	if err != nil && isDuplicateKeyErr(err) {
		return fmt.Errorf("%w: workflow slug 冲突", ErrConflict)
	}
	return err
}

func getReviewWorkflow(s *Store, ctx context.Context, id string) (*ReviewWorkflow, error) {
	var wf ReviewWorkflow
	if err := s.db.WithContext(ctx).Where("id = ?", id).First(&wf).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &wf, nil
}

func getReviewWorkflowBySlug(s *Store, ctx context.Context, slug string) (*ReviewWorkflow, error) {
	var wf ReviewWorkflow
	if err := s.db.WithContext(ctx).Where("slug = ?", slug).First(&wf).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &wf, nil
}

func listReviewWorkflows(s *Store, ctx context.Context, f ListReviewWorkflowsFilter) ([]ReviewWorkflow, int64, error) {
	q := s.db.WithContext(ctx).Model(&ReviewWorkflow{})
	if f.Status != "" {
		q = q.Where("status = ?", f.Status)
	}
	if qq := strings.TrimSpace(f.Query); qq != "" {
		like := "%" + qq + "%"
		// 显式括号：tenant callback 以 AND 追加谓词，未分组会让 OR 逃出租户域。
		q = q.Where("(name LIKE ? OR slug LIKE ?)", like, like)
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	limit := listPage50Max200Fallback.NormalizeLimit(f.Limit)
	if f.Offset < 0 {
		f.Offset = 0
	}
	var rows []ReviewWorkflow
	if err := q.Order("updated_at DESC, id DESC").Limit(limit).Offset(f.Offset).Find(&rows).Error; err != nil {
		return nil, 0, err
	}
	return rows, total, nil
}

func updateReviewWorkflow(s *Store, ctx context.Context, id string, u ReviewWorkflowUpdate) error {
	updates := map[string]any{
		"name":           u.Name,
		"description":    u.Description,
		"schema_version": u.SchemaVersion,
		"config_json":    u.ConfigJSON,
		"dirty":          u.Dirty,
		"updated_by":     u.UpdatedBy,
		"updated_at":     time.Now(),
	}
	return s.withWrite(func() error {
		res := s.db.WithContext(ctx).Model(&ReviewWorkflow{}).Where("id = ?", id).Updates(updates)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			if _, err := getReviewWorkflow(s, ctx, id); err != nil {
				return err
			}
		}
		return nil
	})
}

// softDeleteReviewWorkflow 软删除并级联停用绑定（同 V12 Bot 纪律）。
func softDeleteReviewWorkflow(s *Store, ctx context.Context, id string) error {
	now := time.Now()
	return s.withWrite(func() error {
		return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			res := tx.Model(&ReviewWorkflow{}).Where("id = ?", id).Updates(map[string]any{
				"deleted_at": now,
				"status":     bot.StatusDisabled,
				"updated_at": now,
			})
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected == 0 {
				return ErrNotFound
			}
			return tx.Model(&ReviewWorkflowBinding{}).Where("workflow_id = ?", id).
				Update("enabled", false).Error
		})
	})
}

func publishReviewWorkflowVersion(s *Store, ctx context.Context, workflowID string, expectedCurrent int,
	configJSON, note, createdBy string, copy *ReviewWorkflowUpdate) (*ReviewWorkflowVersion, error) {
	if strings.TrimSpace(configJSON) == "" {
		return nil, fmt.Errorf("storage: workflow 版本快照为空")
	}
	var out *ReviewWorkflowVersion
	err := s.withWrite(func() error {
		return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			var wf ReviewWorkflow
			q := tx.Where("id = ?", workflowID)
			if !s.isSQLite() {
				q = q.Clauses(clause.Locking{Strength: "UPDATE"})
			}
			if err := q.First(&wf).Error; err != nil {
				return reviewWorkflowNotFound(err)
			}
			if wf.CurrentVersion != expectedCurrent {
				return fmt.Errorf("%w: 版本已变化（期望 %d，实际 %d）", ErrConflict, expectedCurrent, wf.CurrentVersion)
			}
			next := wf.CurrentVersion + 1
			v := &ReviewWorkflowVersion{
				TenantID:   wf.TenantID,
				ID:         NewReviewWorkflowVersionID(),
				WorkflowID: wf.ID,
				Version:    next,
				ConfigJSON: configJSON,
				Note:       note,
				CreatedBy:  createdBy,
				CreatedAt:  time.Now(),
			}
			if err := tx.Create(v).Error; err != nil {
				if isDuplicateKeyErr(err) {
					return fmt.Errorf("%w: 版本 %d 已存在", ErrConflict, next)
				}
				return err
			}
			updates := map[string]any{
				"current_version": next,
				"status":          bot.StatusPublished,
				"dirty":           false,
				"updated_at":      time.Now(),
				// 工作副本与快照同事务同步（rpolicy 同款）：常规发布写回等幂，
				// 回滚（发布历史配置）一步到位。
				"config_json": configJSON,
			}
			// 回滚原子性（P2-3③ 同款）：工作副本派生列与快照同事务同步。
			if copy != nil {
				updates["name"] = copy.Name
				updates["description"] = copy.Description
				updates["schema_version"] = copy.SchemaVersion
				updates["config_json"] = copy.ConfigJSON
				updates["updated_by"] = copy.UpdatedBy
			}
			res := tx.Model(&ReviewWorkflow{}).Where("id = ? AND current_version = ?", wf.ID, expectedCurrent).
				Updates(updates)
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected == 0 {
				return fmt.Errorf("%w: 版本已变化", ErrConflict)
			}
			out = v
			return nil
		})
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func listReviewWorkflowVersions(s *Store, ctx context.Context, workflowID string, limit, offset int) ([]ReviewWorkflowVersion, int64, error) {
	q := s.db.WithContext(ctx).Model(&ReviewWorkflowVersion{}).Where("workflow_id = ?", workflowID)
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	limit = listPage50Max200Fallback.NormalizeLimit(limit)
	if offset < 0 {
		offset = 0
	}
	var rows []ReviewWorkflowVersion
	if err := q.Order("version DESC").Limit(limit).Offset(offset).Find(&rows).Error; err != nil {
		return nil, 0, err
	}
	return rows, total, nil
}

func getReviewWorkflowVersion(s *Store, ctx context.Context, workflowID string, version int) (*ReviewWorkflowVersion, error) {
	var v ReviewWorkflowVersion
	if err := s.db.WithContext(ctx).Where("workflow_id = ? AND version = ?", workflowID, version).First(&v).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &v, nil
}

func upsertReviewWorkflowBinding(s *Store, ctx context.Context, b *ReviewWorkflowBinding) error {
	if b == nil {
		return fmt.Errorf("storage: ReviewWorkflowBinding 为 nil")
	}
	if b.ID == "" {
		b.ID = NewReviewWorkflowBindingID()
	}
	if b.CreatedAt.IsZero() {
		b.CreatedAt = time.Now()
	}
	return s.withWrite(func() error {
		return s.db.WithContext(ctx).Clauses(clause.OnConflict{
			Columns: []clause.Column{
				{Name: "tenant_id"}, {Name: "platform"}, {Name: "owner"},
				{Name: "repo"}, {Name: "workflow_id"},
			},
			DoUpdates: clause.AssignmentColumns([]string{"enabled", "priority"}),
		}).Create(b).Error
	})
}

func deleteReviewWorkflowBinding(s *Store, ctx context.Context, workflowID, platform, owner, repo string) error {
	return s.withWrite(func() error {
		res := s.db.WithContext(ctx).Where(
			"workflow_id = ? AND platform = ? AND owner = ? AND repo = ?",
			workflowID, platform, owner, repo).Delete(&ReviewWorkflowBinding{})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return ErrNotFound
		}
		return nil
	})
}

func listReviewWorkflowBindings(s *Store, ctx context.Context, workflowID string) ([]ReviewWorkflowBinding, error) {
	var rows []ReviewWorkflowBinding
	if err := s.db.WithContext(ctx).Where("workflow_id = ?", workflowID).
		Order("priority DESC, created_at ASC").Find(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

func listReviewWorkflowBindingsForRepo(s *Store, ctx context.Context, platform, owner, repo string) ([]ReviewWorkflowBinding, error) {
	var rows []ReviewWorkflowBinding
	if err := s.db.WithContext(ctx).Where(
		"platform = ? AND owner = ? AND repo = ? AND enabled = ?", platform, owner, repo, true).
		Order("priority DESC, created_at ASC").Find(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

func reviewWorkflowNotFound(err error) error {
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return ErrNotFound
	}
	return err
}
