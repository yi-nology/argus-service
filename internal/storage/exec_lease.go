package storage

// exec_lease.go —— 任务执行租约（V14-a 分布式执行平面）：领取授租 + 心跳续约 +
// epoch 围栏。与 leader_leases（选主租约）同一 DB 时钟语义但不共用行——执行租约
// 按 task 一行，owner 语义（holder=RunnerID）是终态围栏的升级锚。
//
// 为什么需要 epoch（ABA 缺口）：终态围栏原判据 status=running + runner_id 在
// **同一 Runner 重领**（stale 复位后同实例再抢到）时判据全中——僵尸执行体的
// 终态写入能覆盖新执行体。epoch 每次领取单调递增，围栏按 (holder, epoch) 钉死，
// 僵尸拿不回写许可（#63 epoch×Intent 强绑定的第一根桩）。
//
// TTL 语义：心跳续期窗口内的执行不会被误收；失租（TTL 过期）后续期被拒，执行
// 的写面仍由 epoch 围栏拒绝——租约管「该不该继续跑」，围栏管「能不能写」。

import (
	"context"
	"errors"
	"time"

	"gorm.io/gorm"

	"github.com/yi-nology/argus/internal/tenant"
)

// ExecLeaseTTL 执行租约 TTL：worker 心跳周期（15~30s 级）按 TTL/3 续约，TTL 给
// 足 4 个心跳周期余量防误收；具体周期由 worker 池自持，此处只定失联判定窗。
const ExecLeaseTTL = 2 * time.Minute

// ExecLease 任务执行租约：一任务一行；epoch 每次领取单调递增（僵尸围栏锚）。
type ExecLease struct {
	TaskID   string `gorm:"column:task_id;primaryKey;size:40"`
	TenantID string `gorm:"column:tenant_id;size:64;not null;default:default;index"`
	Holder   string `gorm:"column:holder;size:64;not null"`
	Epoch    int64  `gorm:"column:epoch;not null;default:1"`
	// HandoffFrom / HandoffAt 主动接管标记（V14-b）：handoff_at 非空 = 控制面
	// 已接管作废本租约（holder 清空、epoch 前进）；下一次领取（acquireExecLeaseTx）
	// 清空标记并换新 holder。旧执行体在续约/围栏点被拒即优雅退场。
	HandoffFrom string     `gorm:"column:handoff_from;size:64"`
	HandoffAt   *time.Time `gorm:"column:handoff_at"`
	ExpiresAt   time.Time  `gorm:"column:expires_at;not null;index"`
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// TableName exec_leases。
func (ExecLease) TableName() string { return "exec_leases" }

// acquireExecLeaseTx 领取授租（claim 同事务）：已有行（前次执行/接管遗留）则
// epoch+1（单调）、holder 与 TTL 更新；返回本次 epoch。重试与接管共用此口——
// epoch 单调递增是围栏判据的锚，任何重领路径都不得跳过它。
func acquireExecLeaseTx(tx *gorm.DB, taskID, tenantID, holder string, now time.Time) (int64, error) {
	if holder == "" {
		return 0, errors.New("storage: exec 租约 holder 为空")
	}
	epoch := int64(1)
	var cur ExecLease
	err := tx.Where("task_id = ?", taskID).First(&cur).Error
	switch {
	case err == nil:
		epoch = cur.Epoch + 1
		// 已有行：显式字段更新，保留原 CreatedAt。不能用新建零值结构体
		// Save（会被 MySQL 8.0 严格模式以 created_at='0000-00-00' 拒绝，
		// Error 1292）。
		updates := map[string]any{
			"tenant_id":  tenantID,
			"holder":     holder,
			"epoch":      epoch,
			"expires_at": now.Add(ExecLeaseTTL),
			// 领取换新 holder：清主动接管标记（V14-b 标记只描述「上一个持有者
			// 已被接管作废」这一事实，新持有者不再继承）。
			"handoff_from": "",
			"handoff_at":   nil,
			"updated_at":   now,
		}
		if err := tx.Model(&ExecLease{}).Where("task_id = ?", taskID).Updates(updates).Error; err != nil {
			return 0, err
		}
		return epoch, nil
	case errors.Is(err, gorm.ErrRecordNotFound):
	default:
		return 0, err
	}
	// 无记录行：由 GORM 自动填充 CreatedAt/UpdatedAt。
	lease := ExecLease{
		TaskID: taskID, TenantID: tenantID, Holder: holder,
		Epoch: epoch, ExpiresAt: now.Add(ExecLeaseTTL),
	}
	if err := tx.Create(&lease).Error; err != nil {
		return 0, err
	}
	return epoch, nil
}

// renewExecLeasesFor 心跳续约（TouchHeartbeatsFor 同点调用）：只续「仍归本实例
// 且未过期」的租约——已过期/已易主的租约是死租，续它等于帮僵尸续命（围栏才是
// 权威，此处只做保活）。返回实际续期条数（观测面）。
func renewExecLeasesFor(db *gorm.DB, holder string, taskIDs []string, now time.Time) (int64, error) {
	if holder == "" || len(taskIDs) == 0 {
		return 0, nil
	}
	res := db.Model(&ExecLease{}).
		Where("holder = ? AND task_id IN ? AND expires_at > ?", holder, taskIDs, now).
		Update("expires_at", now.Add(ExecLeaseTTL))
	return res.RowsAffected, res.Error
}

// RenewExecLease 单执行体自保续期（#366）：执行体在自己的生命周期内按周期调用，
// 只续「本执行体仍持有」的租约——task_id + holder + epoch 匹配且未过期。被接管
// （holder 清空、epoch 前进）或租约过期时返回 held=false 且不续（不帮死租/新租续命）。
// 续约成功时同事务续任务行 heartbeat_at（status=running + runner_id + exec_epoch
// 同锚）与预算预留，与 TouchHeartbeatsFor 同点保活；不依赖 worker 池的在途集合。
func (s *Store) RenewExecLease(ctx context.Context, taskID string, epoch int64) (bool, error) {
	return renewExecLease(s, ctx, taskID, epoch)
}

// renewExecLease 的包级实现（转发壳见 RenewExecLease）。
func renewExecLease(s *Store, ctx context.Context, taskID string, epoch int64) (bool, error) {
	if s == nil || taskID == "" || epoch <= 0 || s.RunnerID == "" {
		return false, nil
	}
	ctx = tenant.WithoutScope(ctx)
	var held bool
	err := s.withWrite(func() error {
		now := time.Now()
		res := s.db.WithContext(ctx).Model(&ExecLease{}).
			Where("task_id = ? AND holder = ? AND epoch = ? AND expires_at > ?", taskID, s.RunnerID, epoch, now).
			Updates(map[string]any{"expires_at": now.Add(ExecLeaseTTL), "updated_at": now})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return nil // 失租（被接管/epoch 前进/已过期）：不续
		}
		hb := s.db.WithContext(ctx).Model(&Task{}).
			Where("id = ? AND status = ? AND runner_id = ? AND exec_epoch = ?",
				taskID, StatusRunning, s.RunnerID, epoch).
			Update("heartbeat_at", now)
		if hb.Error != nil {
			return hb.Error
		}
		if hb.RowsAffected == 0 {
			return nil // 任务行已不归本执行（终态/接管）：本次不当作持有
		}
		if err := s.renewTaskReservations(ctx, []string{taskID}, now); err != nil {
			return err
		}
		held = true
		return nil
	})
	return held, err
}

// releaseExecLease 任务终态后释放租约（尽力而为：终态已由 epoch 围栏把关，释放
// 只影响观测与下轮领取的 epoch 起点；失败不影响正确性）。
func releaseExecLease(db *gorm.DB, taskID, holder string) error {
	if holder == "" {
		return nil
	}
	return db.Where("task_id = ? AND holder = ?", taskID, holder).Delete(&ExecLease{}).Error
}
