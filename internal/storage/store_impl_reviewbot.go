// store_impl_reviewbot.go —— ReviewBot 持久化包级实现（转发壳见
// store_reviewbot.go）。
//
// 版本发布是唯一跨两表的写：锁 bot 行 → 校验 current_version 未变 → 插入
// 快照 → 更新 current_version/status/dirty。并发发布只能一个成功（另一个
// ErrConflict），版本号不跳号。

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

func createReviewBot(s *Store, ctx context.Context, rb *ReviewBot) error {
	if rb == nil {
		return fmt.Errorf("storage: ReviewBot 为 nil")
	}
	if rb.ID == "" {
		rb.ID = NewReviewBotID()
	}
	if rb.Status == "" {
		rb.Status = bot.StatusDraft
	}
	if rb.SchemaVersion == "" {
		rb.SchemaVersion = bot.SchemaV1
	}
	if rb.CreatedAt.IsZero() {
		rb.CreatedAt = time.Now()
	}
	rb.UpdatedAt = rb.CreatedAt
	return s.withWrite(func() error {
		err := s.db.WithContext(ctx).Create(rb).Error
		if err != nil {
			if isDuplicateKeyErr(err) {
				return fmt.Errorf("%w: slug %q 已存在", ErrConflict, rb.Slug)
			}
			return err
		}
		return nil
	})
}

func getReviewBot(s *Store, ctx context.Context, id string) (*ReviewBot, error) {
	var rb ReviewBot
	if err := s.db.WithContext(ctx).Where("id = ?", id).First(&rb).Error; err != nil {
		return nil, reviewBotNotFound(err)
	}
	return &rb, nil
}

func getReviewBotBySlug(s *Store, ctx context.Context, slug string) (*ReviewBot, error) {
	var rb ReviewBot
	if err := s.db.WithContext(ctx).Where("slug = ?", slug).First(&rb).Error; err != nil {
		return nil, reviewBotNotFound(err)
	}
	return &rb, nil
}

func listReviewBots(s *Store, ctx context.Context, f ListReviewBotsFilter) ([]ReviewBot, int64, error) {
	q := s.db.WithContext(ctx).Model(&ReviewBot{})
	if f.Status != "" {
		q = q.Where("status = ?", f.Status)
	}
	if f.Role != "" {
		q = q.Where("role = ?", f.Role)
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
	var rows []ReviewBot
	if err := q.Order("updated_at DESC, id DESC").Limit(limit).Offset(f.Offset).Find(&rows).Error; err != nil {
		return nil, 0, err
	}
	return rows, total, nil
}

func updateReviewBot(s *Store, ctx context.Context, id string, u ReviewBotUpdate) error {
	updates := map[string]any{
		"name":            u.Name,
		"description":     u.Description,
		"role":            u.Role,
		"harness":         u.Harness,
		"execution_mode":  u.ExecutionMode,
		"gate_mode":       u.GateMode,
		"instructions":    u.Instructions,
		"skill_refs_json": u.SkillRefsJSON,
		"triggers_json":   u.TriggersJSON,
		"execution_json":  u.ExecutionJSON,
		"model":           u.Model,
		"schema_version":  u.SchemaVersion,
		"dirty":           u.Dirty,
		"updated_by":      u.UpdatedBy,
		"updated_at":      time.Now(),
	}
	return s.withWrite(func() error {
		res := s.db.WithContext(ctx).Model(&ReviewBot{}).Where("id = ?", id).Updates(updates)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return reviewBotExistsOrNotFound(s, ctx, id)
		}
		return nil
	})
}

// softDeleteReviewBot 软删除 Bot 并级联停用其绑定（设计 §9：
// 「绑定级联停用（不物理删）」）——绑定行保留作审计/回溯，但不再参与分派，
// 避免删除 Bot 后该仓所有任务因 stale 绑定 fail-closed。
func softDeleteReviewBot(s *Store, ctx context.Context, id string) error {
	now := time.Now()
	return s.withWrite(func() error {
		return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			res := tx.Model(&ReviewBot{}).Where("id = ?", id).Updates(map[string]any{
				"deleted_at": now,
				"status":     bot.StatusDisabled,
				"updated_at": now,
			})
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected == 0 {
				return reviewBotExistsOrNotFound(s, ctx, id)
			}
			return tx.Model(&ReviewBotBinding{}).Where("bot_id = ?", id).
				Update("enabled", false).Error
		})
	})
}

func publishReviewBotVersion(s *Store, ctx context.Context, botID string, expectedCurrent int,
	configJSON, note, createdBy string, copy *ReviewBotUpdate) (*ReviewBotVersion, error) {
	if strings.TrimSpace(configJSON) == "" {
		return nil, fmt.Errorf("storage: 版本快照为空")
	}
	var out *ReviewBotVersion
	err := s.withWrite(func() error {
		return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			var rb ReviewBot
			q := tx.Where("id = ?", botID)
			if !s.isSQLite() {
				q = q.Clauses(clause.Locking{Strength: "UPDATE"})
			}
			if err := q.First(&rb).Error; err != nil {
				return reviewBotNotFound(err)
			}
			if rb.CurrentVersion != expectedCurrent {
				return fmt.Errorf("%w: 版本已变化（期望 %d，实际 %d）", ErrConflict, expectedCurrent, rb.CurrentVersion)
			}
			next := rb.CurrentVersion + 1
			v := &ReviewBotVersion{
				TenantID:   rb.TenantID,
				ID:         NewReviewBotVersionID(),
				BotID:      rb.ID,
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
			}
			// 回滚原子性（P2-3③ 同款）：工作副本派生列与快照同事务同步。
			if copy != nil {
				updates["name"] = copy.Name
				updates["description"] = copy.Description
				updates["role"] = copy.Role
				updates["harness"] = copy.Harness
				updates["execution_mode"] = copy.ExecutionMode
				updates["gate_mode"] = copy.GateMode
				updates["instructions"] = copy.Instructions
				updates["skill_refs_json"] = copy.SkillRefsJSON
				updates["triggers_json"] = copy.TriggersJSON
				updates["execution_json"] = copy.ExecutionJSON
				updates["model"] = copy.Model
				updates["schema_version"] = copy.SchemaVersion
				updates["updated_by"] = copy.UpdatedBy
			}
			res := tx.Model(&ReviewBot{}).Where("id = ? AND current_version = ?", rb.ID, expectedCurrent).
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

func listReviewBotVersions(s *Store, ctx context.Context, botID string, limit, offset int) ([]ReviewBotVersion, int64, error) {
	q := s.db.WithContext(ctx).Model(&ReviewBotVersion{}).Where("bot_id = ?", botID)
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	limit = listPage50Max200Fallback.NormalizeLimit(limit)
	if offset < 0 {
		offset = 0
	}
	var rows []ReviewBotVersion
	if err := q.Order("version DESC").Limit(limit).Offset(offset).Find(&rows).Error; err != nil {
		return nil, 0, err
	}
	return rows, total, nil
}

func getReviewBotVersion(s *Store, ctx context.Context, botID string, version int) (*ReviewBotVersion, error) {
	var v ReviewBotVersion
	err := s.db.WithContext(ctx).Where("bot_id = ? AND version = ?", botID, version).First(&v).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &v, nil
}

// reviewBotExistsOrNotFound RowsAffected==0 时区分「值未变」与「不存在」。
func reviewBotExistsOrNotFound(s *Store, ctx context.Context, id string) error {
	var cnt int64
	if err := s.db.WithContext(ctx).Model(&ReviewBot{}).Where("id = ?", id).Count(&cnt).Error; err != nil {
		return err
	}
	if cnt == 0 {
		return ErrNotFound
	}
	return nil
}

func reviewBotNotFound(err error) error {
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return ErrNotFound
	}
	return err
}

func upsertReviewBotBinding(s *Store, ctx context.Context, b *ReviewBotBinding) error {
	if b == nil {
		return fmt.Errorf("storage: ReviewBotBinding 为 nil")
	}
	if b.ID == "" {
		b.ID = NewReviewBotBindingID()
	}
	if b.CreatedAt.IsZero() {
		b.CreatedAt = time.Now()
	}
	return s.withWrite(func() error {
		return s.db.WithContext(ctx).Clauses(clause.OnConflict{
			Columns: []clause.Column{
				{Name: "tenant_id"}, {Name: "platform"}, {Name: "owner"},
				{Name: "repo"}, {Name: "bot_id"},
			},
			DoUpdates: clause.AssignmentColumns([]string{"enabled", "priority"}),
		}).Create(b).Error
	})
}

func deleteReviewBotBinding(s *Store, ctx context.Context, botID, platform, owner, repo string) error {
	return s.withWrite(func() error {
		res := s.db.WithContext(ctx).Where(
			"bot_id = ? AND platform = ? AND owner = ? AND repo = ?",
			botID, platform, owner, repo).Delete(&ReviewBotBinding{})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return ErrNotFound
		}
		return nil
	})
}

func listReviewBotBindings(s *Store, ctx context.Context, botID string) ([]ReviewBotBinding, error) {
	var rows []ReviewBotBinding
	if err := s.db.WithContext(ctx).Where("bot_id = ?", botID).
		Order("priority DESC, created_at ASC").Find(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

func listReviewBotBindingsForRepo(s *Store, ctx context.Context, platform, owner, repo string) ([]ReviewBotBinding, error) {
	var rows []ReviewBotBinding
	if err := s.db.WithContext(ctx).Where(
		"platform = ? AND owner = ? AND repo = ? AND enabled = ?", platform, owner, repo, true).
		Order("priority DESC, created_at ASC").Find(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}
