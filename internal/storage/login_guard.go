// login_guard.go —— 登录防爆破共享计数态（#143）。
//
// 守卫的失败计数/锁态此前是进程内 map：多副本各算各的（有效阈值 ×N）、
// 锁不共享、重启即解封。本表把态落库，副本间/重启后一致；单副本纯内存
// 快路仍可单独工作（无 store 注入时 service 层不落库，单测用）。
package storage

import (
	"context"
	"errors"
	"time"

	"gorm.io/gorm"
)

// LoginGuard 单 key（u:tenant:username 或 ip:addr）的失败计数态。
type LoginGuard struct {
	Key         string `gorm:"primaryKey;size:255"`
	Failures    int    `gorm:"not null;default:0"`
	FirstAt     time.Time
	LockedUntil time.Time
	UpdatedAt   time.Time
}

// TableName GORM 表名（与 schema.sql 的 login_guards 对齐）。
func (LoginGuard) TableName() string { return "login_guards" }

// GetLoginGuard 读单 key 态；不存在回 (nil, nil)。
func (s *AuthStore) GetLoginGuard(ctx context.Context, key string) (*LoginGuard, error) {
	var row LoginGuard
	err := s.db.WithContext(ctx).Where("key = ?", key).First(&row).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return &row, nil
}

// SaveLoginGuard upsert 单 key 态（读改写兜底：窗口重置语义在 service 层）。
func (s *AuthStore) SaveLoginGuard(ctx context.Context, row *LoginGuard) error {
	return s.withWrite(func() error {
		row.UpdatedAt = time.Now()
		// OnConflict 全方言（sqlite/postgres/mysql）可用；主键冲突整体覆盖。
		return s.db.WithContext(ctx).Save(row).Error
	})
}

// DeleteLoginGuard 清单 key（登录成功清零）。
func (s *AuthStore) DeleteLoginGuard(ctx context.Context, key string) error {
	return s.withWrite(func() error {
		return s.db.WithContext(ctx).Where("key = ?", key).Delete(&LoginGuard{}).Error
	})
}

// PurgeLoginGuards 清理长期未更新的孤儿行（防表膨胀；调用方机会式触发）。
func (s *AuthStore) PurgeLoginGuards(ctx context.Context, olderThan time.Time) (int64, error) {
	var n int64
	err := s.withWrite(func() error {
		r := s.db.WithContext(ctx).Where("updated_at < ?", olderThan).Delete(&LoginGuard{})
		n = r.RowsAffected
		return r.Error
	})
	return n, err
}
