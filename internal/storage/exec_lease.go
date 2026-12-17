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
	"errors"
	"time"

	"gorm.io/gorm"
)

// ExecLeaseTTL 执行租约 TTL：worker 心跳周期（15~30s 级）按 TTL/3 续约，TTL 给
// 足 4 个心跳周期余量防误收；具体周期由 worker 池自持，此处只定失联判定窗。
const ExecLeaseTTL = 2 * time.Minute

// ExecLease 任务执行租约：一任务一行；epoch 每次领取单调递增（僵尸围栏锚）。
type ExecLease struct {
	TaskID    string    `gorm:"column:task_id;primaryKey;size:40"`
	TenantID  string    `gorm:"column:tenant_id;size:64;not null;default:default;index"`
	Holder    string    `gorm:"column:holder;size:64;not null"`
	Epoch     int64     `gorm:"column:epoch;not null;default:1"`
	ExpiresAt time.Time `gorm:"column:expires_at;not null;index"`
	CreatedAt time.Time
	UpdatedAt time.Time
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
	expiresAt := now.Add(ExecLeaseTTL)
	var cur ExecLease
	err := tx.Where("task_id = ?", taskID).First(&cur).Error
	switch {
	case err == nil:
		// 仅更新可变字段，保留原 CreatedAt；避免 tx.Save 在 MySQL 8.0 严格模式下
		// 因零值 CreatedAt 或同秒更新 RowsAffected=0 触发 INSERT '0000-00-00' (Error 1292)。
		epoch := cur.Epoch + 1
		if err := tx.Model(&ExecLease{}).Where("task_id = ?", taskID).Updates(map[string]any{
			"tenant_id":  tenantID,
			"holder":     holder,
			"epoch":      epoch,
			"expires_at": expiresAt,
			"updated_at": now,
		}).Error; err != nil {
			return 0, err
		}
		return epoch, nil
	case errors.Is(err, gorm.ErrRecordNotFound):
		lease := ExecLease{
			TaskID:    taskID,
			TenantID:  tenantID,
			Holder:    holder,
			Epoch:     1,
			ExpiresAt: expiresAt,
			CreatedAt: now,
			UpdatedAt: now,
		}
		if err := tx.Create(&lease).Error; err != nil {
			return 0, err
		}
		return 1, nil
	default:
		return 0, err
	}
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

// releaseExecLease 任务终态后释放租约（尽力而为：终态已由 epoch 围栏把关，释放
// 只影响观测与下轮领取的 epoch 起点；失败不影响正确性）。
func releaseExecLease(db *gorm.DB, taskID, holder string) error {
	if holder == "" {
		return nil
	}
	return db.Where("task_id = ? AND holder = ?", taskID, holder).Delete(&ExecLease{}).Error
}
