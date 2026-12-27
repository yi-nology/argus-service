// side_effects_epoch.go —— V14-c epoch × Intent 强绑定（#347）。
//
// side_effects.epoch 记录授予执行意图时执行体的执行 epoch（0 = 存量行/无执行
// 围栏路径，行为与旧版一致）。Confirm（Renew）与 Commit（Complete）除令牌/
// 持有者/租约校验外额外校验执行 epoch 未易主：
//   - ctx 执行围栏必须存在且 epoch 与意图一致（调用方不能串用别次执行的围栏）；
//   - DB 权威：exec_leases 行仍归该 epoch 且未过期（主动接管/重领后 epoch 前进、
//     holder 清空或租约过期 → 拒绝）。
//
// 拒绝返回 wrap sideeffect.ErrFenceStale：kernel 归类为 ErrLeaseLost（非存储
// 故障），effect.Do 不降级直通——僵尸被拒而非降级。
// Abandon/MarkUncertain 不加强校验（清理路径：kernel 在资格检查失败后会调
// Abandon 撤销意图；强校验会把 Key 卡死在「未裁决意图」上）。
package storage

import (
	"context"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"

	"github.com/yi-nology/goagent-kernel/sideeffect"
)

// execEpochErr 校验执行意图绑定的 epoch 仍归当前执行体且执行租约仍有效。
// 无 epoch（0）的历史/无围栏路径直接放行（向后兼容）。调用方须持事务。
func (s *SideEffectStore) execEpochErr(tx *gorm.DB, ctx context.Context, a *sideEffectRow, now time.Time) error {
	if a.Epoch <= 0 {
		return nil
	}
	f, ok := ExecFenceFromContext(ctx)
	if !ok || f.TaskID == "" || f.Epoch != a.Epoch {
		return fmt.Errorf("storage: 执行 epoch 已易主（调用方执行围栏与意图 epoch 不一致）: %w", sideeffect.ErrFenceStale)
	}
	var lease ExecLease
	err := s.lockQuery(tx).Where("task_id = ?", f.TaskID).Take(&lease).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return fmt.Errorf("storage: 执行租约已不存在（任务已终态/已接管）: %w", sideeffect.ErrFenceStale)
		}
		return fmt.Errorf("storage: 读执行租约失败: %w", err)
	}
	if lease.Epoch != a.Epoch || lease.Holder == "" || !lease.ExpiresAt.After(now) {
		return fmt.Errorf("storage: 执行 epoch 已易主（当前 epoch=%d holder=%q）: %w", lease.Epoch, lease.Holder, sideeffect.ErrFenceStale)
	}
	return nil
}

// grantEpoch 授予执行意图时写入的执行 epoch：ctx 无围栏（非任务执行面/测试
// 契约套件）记 0，保持存量兼容语义。
func grantEpoch(ctx context.Context) int64 {
	if f, ok := ExecFenceFromContext(ctx); ok && f.TaskID != "" && f.Epoch > 0 {
		return f.Epoch
	}
	return 0
}
