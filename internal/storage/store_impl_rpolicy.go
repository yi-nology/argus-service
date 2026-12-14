// store_impl_rpolicy.go —— ReviewPolicy 存储实现（#16 后半批次 1b）。包级
// 函数 + Store 一行转发壳（god-object 阈值纪律，hprofile 同款）。发布 CAS
// 事务模板与 publishHarnessProfileVersion 同款（withWrite+Transaction+行锁
// +RowsAffected 双保险）；软删=disabled+deleted_at；slug 唯一索引兜底，
// 1062/23505 由 service 层归一 409。

package storage

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ErrReviewPolicyNotFound 软删/不存在（errors.Is 可判）。
var ErrReviewPolicyNotFound = errors.New("storage: review policy 不存在")

// mapRPolicyErr gorm 错误归一（record not found → ErrReviewPolicyNotFound）。
func mapRPolicyErr(err error) error {
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return ErrReviewPolicyNotFound
	}
	return err
}

// createReviewPolicy 新建草稿（slug 同租户唯一冲突归一 ErrConflict——
// SQLite 2067 / MySQL 1062 / PG 23505 三方言由 isDuplicateKeyErr 统一识别，
// service 层转 409）。
func createReviewPolicy(s *Store, ctx context.Context, p *ReviewPolicy) error {
	if err := s.db.WithContext(ctx).Create(p).Error; err != nil {
		if isDuplicateKeyErr(err) {
			return fmt.Errorf("%w: slug 已存在", ErrConflict)
		}
		return err
	}
	return nil
}

// getReviewPolicy 按 ID（软删排除）。
func getReviewPolicy(s *Store, ctx context.Context, id string) (*ReviewPolicy, error) {
	var p ReviewPolicy
	if err := s.db.WithContext(ctx).
		Where("id = ? AND deleted_at IS NULL", id).First(&p).Error; err != nil {
		return nil, mapRPolicyErr(err)
	}
	return &p, nil
}

// getReviewPolicyBySlug 按 slug（软删排除）。
func getReviewPolicyBySlug(s *Store, ctx context.Context, slug string) (*ReviewPolicy, error) {
	var p ReviewPolicy
	if err := s.db.WithContext(ctx).
		Where("slug = ? AND deleted_at IS NULL", slug).First(&p).Error; err != nil {
		return nil, mapRPolicyErr(err)
	}
	return &p, nil
}

// listReviewPolicies 列表（status/搜索 + 总数；软删排除）。
func listReviewPolicies(s *Store, ctx context.Context, f ListReviewPoliciesFilter) ([]ReviewPolicy, int64, error) {
	q := s.db.WithContext(ctx).Model(&ReviewPolicy{}).Where("deleted_at IS NULL")
	if f.Status != "" {
		q = q.Where("status = ?", f.Status)
	}
	if f.Search != "" {
		q = q.Where("slug LIKE ? OR name LIKE ?", "%"+f.Search+"%", "%"+f.Search+"%")
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var out []ReviewPolicy
	if err := q.Order("updated_at DESC").Limit(f.Limit).Offset(f.Offset).
		Find(&out).Error; err != nil {
		return nil, 0, err
	}
	return out, total, nil
}

// updateReviewPolicy 工作副本字段更新（nil=不改；置 dirty；发布/软删走专用方法）。
func updateReviewPolicy(s *Store, ctx context.Context, id string, u ReviewPolicyUpdate) error {
	sets := map[string]any{}
	if u.Name != nil {
		sets["name"] = *u.Name
	}
	if u.Description != nil {
		sets["description"] = *u.Description
	}
	if u.ConfigJSON != nil {
		sets["config_json"] = *u.ConfigJSON
	}
	if u.SchemaVersion != nil {
		sets["schema_version"] = *u.SchemaVersion
	}
	sets["dirty"] = true
	sets["updated_by"] = u.UpdatedBy
	sets["updated_at"] = time.Now()
	res := s.db.WithContext(ctx).Model(&ReviewPolicy{}).
		Where("id = ? AND deleted_at IS NULL", id).Updates(sets)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return ErrReviewPolicyNotFound
	}
	return nil
}

// softDeleteReviewPolicy 软删（status=disabled + deleted_at；绑定拒删由
// service 层先查 ListReviewPolicyBindings 后处置）。
// softDeleteReviewPolicy 软删（P2-3：绑定拒删与软删同事务原子化——原
// service 层「查绑定→软删」两步窗口内可落绑产生悬空绑定。锁策略行与
// 绑定侧 anchorPolicyAlive 同锁序串行化：绑定先落则此处数到绑定 →
// ErrConflict（service 409），删除先落则绑定锚读不到行 → 404）。
func softDeleteReviewPolicy(s *Store, ctx context.Context, id string) error {
	return s.withWrite(func() error {
		return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			var p ReviewPolicy
			q := tx.Where("id = ? AND deleted_at IS NULL", id)
			if !s.isSQLite() {
				q = q.Clauses(clause.Locking{Strength: "UPDATE"})
			}
			if err := q.First(&p).Error; err != nil {
				return mapRPolicyErr(err)
			}
			var bound int64
			if err := tx.Model(&ReviewPolicyBinding{}).
				Where("policy_id = ?", id).Count(&bound).Error; err != nil {
				return err
			}
			if bound > 0 {
				return fmt.Errorf("%w: 仍被 %d 个仓库绑定", ErrConflict, bound)
			}
			res := tx.Model(&ReviewPolicy{}).
				Where("id = ? AND deleted_at IS NULL", id).
				Updates(map[string]any{
					"status":     rpolicyStatusDisabled,
					"deleted_at": time.Now(),
					"updated_at": time.Now(),
				})
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected == 0 {
				return ErrReviewPolicyNotFound
			}
			return nil
		})
	})
}

// publishReviewPolicyVersion 发布新版本（CAS：行锁读 current_version 对账
// expectedCurrent，不符返回 ErrConflict；快照落 versions 后前移指针，
// RowsAffected 二次校验防并发窗口）。
func publishReviewPolicyVersion(s *Store, ctx context.Context, policyID string,
	expectedCurrent int, configJSON, note, createdBy string) (*ReviewPolicyVersion, error) {
	if strings.TrimSpace(configJSON) == "" {
		return nil, fmt.Errorf("storage: 版本快照为空")
	}
	var out *ReviewPolicyVersion
	err := s.withWrite(func() error {
		return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			var p ReviewPolicy
			q := tx.Where("id = ? AND deleted_at IS NULL", policyID)
			if !s.isSQLite() {
				q = q.Clauses(clause.Locking{Strength: "UPDATE"})
			}
			if err := q.First(&p).Error; err != nil {
				return mapRPolicyErr(err)
			}
			if p.CurrentVersion != expectedCurrent {
				return fmt.Errorf("%w: 版本已变化（期望 %d，实际 %d）", ErrConflict, expectedCurrent, p.CurrentVersion)
			}
			next := p.CurrentVersion + 1
			v := &ReviewPolicyVersion{
				TenantID:   p.TenantID,
				ID:         NewReviewPolicyVersionID(),
				PolicyID:   p.ID,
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
			res := tx.Model(&ReviewPolicy{}).
				Where("id = ? AND current_version = ?", p.ID, expectedCurrent).
				Updates(map[string]any{
					"current_version": next,
					// 工作副本与快照同事务同步：回滚（发布历史配置）一步到位，
					// 不再需要发布前单独改写工作副本（P2-3③ 两步不原子）。
					// 常规发布 configJSON 即工作副本现值，写回等幂。
					"config_json":     configJSON,
					"status":          rpolicyStatusPublished,
					"dirty":           false,
					"updated_at":      time.Now(),
				})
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

// listReviewPolicyVersions 版本历史（version 降序）。
func listReviewPolicyVersions(s *Store, ctx context.Context, policyID string, limit, offset int) ([]ReviewPolicyVersion, int64, error) {
	q := s.db.WithContext(ctx).Model(&ReviewPolicyVersion{}).Where("policy_id = ?", policyID)
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var out []ReviewPolicyVersion
	if err := q.Order("version DESC").Limit(limit).Offset(offset).Find(&out).Error; err != nil {
		return nil, 0, err
	}
	return out, total, nil
}

// getReviewPolicyVersion 取指定版本（version<=0 = 取 current）。
func getReviewPolicyVersion(s *Store, ctx context.Context, policyID string, version int) (*ReviewPolicyVersion, error) {
	if version <= 0 {
		var p ReviewPolicy
		if err := s.db.WithContext(ctx).
			Where("id = ? AND deleted_at IS NULL", policyID).First(&p).Error; err != nil {
			return nil, mapRPolicyErr(err)
		}
		version = p.CurrentVersion
	}
	var v ReviewPolicyVersion
	if err := s.db.WithContext(ctx).
		Where("policy_id = ? AND version = ?", policyID, version).First(&v).Error; err != nil {
		return nil, mapRPolicyErr(err)
	}
	return &v, nil
}
