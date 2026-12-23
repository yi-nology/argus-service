// store_impl_hprofile.go —— HarnessProfile 持久化包级实现。
//
// 版本发布是唯一跨两表的写：锁 profile 行 → 校验 current_version 未变 → 插入
// 快照 → 更新 current_version/status/dirty。并发发布只能一个成功（另一个
// ErrConflict），版本号不跳号。与 ReviewBot 同构；profile 无 bindings 表，
// 软删除只置 disabled（引用它的 Bot 运行期 fail-closed）。

package storage

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/yi-nology/argus/internal/hprofile"
)

func createHarnessProfile(s *Store, ctx context.Context, hp *HarnessProfile) error {
	if hp == nil {
		return fmt.Errorf("storage: HarnessProfile 为 nil")
	}
	if hp.ID == "" {
		hp.ID = NewHarnessProfileID()
	}
	if hp.Status == "" {
		hp.Status = hprofile.StatusDraft
	}
	if hp.SchemaVersion == "" {
		hp.SchemaVersion = hprofile.SchemaV1
	}
	if hp.CreatedAt.IsZero() {
		hp.CreatedAt = time.Now()
	}
	hp.UpdatedAt = hp.CreatedAt
	return s.withWrite(func() error {
		err := s.db.WithContext(ctx).Create(hp).Error
		if err != nil {
			if isDuplicateKeyErr(err) {
				return fmt.Errorf("%w: slug %q 已存在", ErrConflict, hp.Slug)
			}
			return err
		}
		return nil
	})
}

func getHarnessProfile(s *Store, ctx context.Context, id string) (*HarnessProfile, error) {
	var hp HarnessProfile
	if err := s.db.WithContext(ctx).Where("id = ?", id).First(&hp).Error; err != nil {
		return nil, harnessProfileNotFound(err)
	}
	return &hp, nil
}

func getHarnessProfileBySlug(s *Store, ctx context.Context, slug string) (*HarnessProfile, error) {
	var hp HarnessProfile
	if err := s.db.WithContext(ctx).Where("slug = ?", slug).First(&hp).Error; err != nil {
		return nil, harnessProfileNotFound(err)
	}
	return &hp, nil
}

func listHarnessProfiles(s *Store, ctx context.Context, f ListHarnessProfilesFilter) ([]HarnessProfile, int64, error) {
	q := s.db.WithContext(ctx).Model(&HarnessProfile{})
	if f.Status != "" {
		q = q.Where("status = ?", f.Status)
	}
	if f.Harness != "" {
		q = q.Where("harness = ?", f.Harness)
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
	var rows []HarnessProfile
	if err := q.Order("updated_at DESC, id DESC").Limit(limit).Offset(f.Offset).Find(&rows).Error; err != nil {
		return nil, 0, err
	}
	return rows, total, nil
}

func updateHarnessProfile(s *Store, ctx context.Context, id string, u HarnessProfileUpdate) error {
	updates := map[string]any{
		"name":           u.Name,
		"description":    u.Description,
		"harness":        u.Harness,
		"execution_json": u.ExecutionJSON,
		"model":          u.Model,
		"schema_version": u.SchemaVersion,
		"dirty":          u.Dirty,
		"updated_by":     u.UpdatedBy,
		"updated_at":     time.Now(),
	}
	return s.withWrite(func() error {
		res := s.db.WithContext(ctx).Model(&HarnessProfile{}).Where("id = ?", id).Updates(updates)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return harnessProfileExistsOrNotFound(s, ctx, id)
		}
		return nil
	})
}

func softDeleteHarnessProfile(s *Store, ctx context.Context, id string) error {
	now := time.Now()
	return s.withWrite(func() error {
		res := s.db.WithContext(ctx).Model(&HarnessProfile{}).Where("id = ?", id).Updates(map[string]any{
			"deleted_at": now,
			"status":     hprofile.StatusDisabled,
			"updated_at": now,
		})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return harnessProfileExistsOrNotFound(s, ctx, id)
		}
		return nil
	})
}

func publishHarnessProfileVersion(s *Store, ctx context.Context, profileID string, expectedCurrent int,
	configJSON, note, createdBy string, copy *HarnessProfileUpdate) (*HarnessProfileVersion, error) {
	if strings.TrimSpace(configJSON) == "" {
		return nil, fmt.Errorf("storage: 版本快照为空")
	}
	var out *HarnessProfileVersion
	err := s.withWrite(func() error {
		return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			var hp HarnessProfile
			q := tx.Where("id = ?", profileID)
			if !s.isSQLite() {
				q = q.Clauses(clause.Locking{Strength: "UPDATE"})
			}
			if err := q.First(&hp).Error; err != nil {
				return harnessProfileNotFound(err)
			}
			if hp.CurrentVersion != expectedCurrent {
				return fmt.Errorf("%w: 版本已变化（期望 %d，实际 %d）", ErrConflict, expectedCurrent, hp.CurrentVersion)
			}
			next := hp.CurrentVersion + 1
			v := &HarnessProfileVersion{
				TenantID:   hp.TenantID,
				ID:         NewHarnessProfileVersionID(),
				ProfileID:  hp.ID,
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
				"status":          hprofile.StatusPublished,
				"dirty":           false,
				"updated_at":      time.Now(),
			}
			// 回滚原子性（P2-3③ 同款）：工作副本派生列与快照同事务同步——
			// copy 非 nil 时「回写工作副本 + 发布新 head」两步合一，CAS 失败
			// 整体回滚不留分叉态。
			if copy != nil {
				updates["name"] = copy.Name
				updates["description"] = copy.Description
				updates["harness"] = copy.Harness
				updates["execution_json"] = copy.ExecutionJSON
				updates["model"] = copy.Model
				updates["schema_version"] = copy.SchemaVersion
				updates["updated_by"] = copy.UpdatedBy
			}
			res := tx.Model(&HarnessProfile{}).Where("id = ? AND current_version = ?", hp.ID, expectedCurrent).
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

func listHarnessProfileVersions(s *Store, ctx context.Context, profileID string, limit, offset int) ([]HarnessProfileVersion, int64, error) {
	q := s.db.WithContext(ctx).Model(&HarnessProfileVersion{}).Where("profile_id = ?", profileID)
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	limit = listPage50Max200Fallback.NormalizeLimit(limit)
	if offset < 0 {
		offset = 0
	}
	var rows []HarnessProfileVersion
	if err := q.Order("version DESC").Limit(limit).Offset(offset).Find(&rows).Error; err != nil {
		return nil, 0, err
	}
	return rows, total, nil
}

func getHarnessProfileVersion(s *Store, ctx context.Context, profileID string, version int) (*HarnessProfileVersion, error) {
	var v HarnessProfileVersion
	err := s.db.WithContext(ctx).Where("profile_id = ? AND version = ?", profileID, version).First(&v).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &v, nil
}

// harnessProfileExistsOrNotFound RowsAffected==0 时区分「值未变」与「不存在」。
func harnessProfileExistsOrNotFound(s *Store, ctx context.Context, id string) error {
	var cnt int64
	if err := s.db.WithContext(ctx).Model(&HarnessProfile{}).Where("id = ?", id).Count(&cnt).Error; err != nil {
		return err
	}
	if cnt == 0 {
		return ErrNotFound
	}
	return nil
}

func harnessProfileNotFound(err error) error {
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return ErrNotFound
	}
	return err
}
