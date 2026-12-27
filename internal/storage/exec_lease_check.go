// exec_lease_check.go —— V14-b 接管/失租检查点（runner 围栏点）的只读判据。
//
// 检查点只读：执行租约仍归本执行体（holder + epoch 匹配且未过期）才允许继续跑；
// 被主动接管（holder 清空、epoch 前进）或租约过期即失租 → 优雅退场。真正的写面
// 围栏仍是 FinishTaskFenced（status + runner_id + exec_epoch 条件更新）。

package storage

import (
	"context"
	"errors"
	"time"

	"gorm.io/gorm"

	"github.com/yi-nology/argus/internal/tenant"
)

// ExecLeaseHeld 本执行体是否仍持有任务执行租约（V14-b）：行在、holder 与 epoch
// 匹配且租约未过期才算仍持有。空 holder/epoch（无租约兼容路径）返回 true。
// 跨租户运维口径：task_id 全局唯一（UUID），显式 WithoutScope + 谓词自拼。
func (s *Store) ExecLeaseHeld(ctx context.Context, taskID, holder string, epoch int64) (bool, error) {
	return execLeaseHeld(s, ctx, taskID, holder, epoch)
}

// execLeaseHeld 的包级实现（转发壳见 ExecLeaseHeld）。
func execLeaseHeld(s *Store, ctx context.Context, taskID, holder string, epoch int64) (bool, error) {
	if holder == "" || epoch <= 0 {
		return true, nil
	}
	var lease ExecLease
	err := s.db.WithContext(tenant.WithoutScope(ctx)).
		Where("task_id = ? AND holder = ? AND epoch = ?", taskID, holder, epoch).
		First(&lease).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return false, nil
		}
		return false, err
	}
	return lease.ExpiresAt.After(time.Now()), nil
}
