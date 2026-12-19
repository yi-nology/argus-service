// task_requeue.go —— 停机主动回队（package-level 函数，不扩 Store 方法集）。
//
// 背景：优雅停机宽限期到点后 worker pool 硬取消 ctx，旧实现把任务留在 running
// 等心跳过期由 reaper 复位——复位会递增 attempt，发布频繁的集群里同一任务被
// 多次发布打断就触发 DefaultMaxReclaims 死信（生产曾出现 17 次「多次异常中断」
// 死信）。停机打断不是任务失败：主动回队 pending 且不消耗 attempt，下次领取
// 由 R1/R2/R4 检查点续审。进程崩溃/OOM 不走本路径，仍由心跳过期复位并计上
// 限，毒任务保护不变。
package storage

import (
	"context"
	"time"

	"github.com/yi-nology/argus/internal/tenant"
)

// RequeueInterruptedTask 把本实例仍在 running 的任务主动放回 pending：
//   - 条件围栏：id + status=running + runner_id + exec_epoch（>0 时）全部匹配
//     才更新——已被其他实例接管 / 操作员终止 / 已完成的任务一律不动；
//   - 不递增 attempt，不清空终态外字段，只清 runner/heartbeat/失败痕迹；
//   - 同事务释放该任务未核销的预算预留（下次领取再按额度重新预留）。
//
// 返回 true 表示实际回队；false 表示条件不匹配（别人已处理/已易主）。
func RequeueInterruptedTask(ctx context.Context, s *Store, taskID, runnerID string, epoch int64) (bool, error) {
	if s == nil || taskID == "" || runnerID == "" {
		return false, nil
	}
	ctx = tenant.WithoutScope(ctx)
	var requeued bool
	err := s.withWrite(func() error {
		now := time.Now()
		q := s.db.WithContext(ctx).Model(&Task{}).
			Where("id = ? AND status = ? AND runner_id = ?", taskID, StatusRunning, runnerID)
		if epoch > 0 {
			q = q.Where("exec_epoch = ?", epoch)
		}
		res := q.Updates(map[string]any{
			"status":        StatusPending,
			"runner_id":     "",
			"heartbeat_at":  nil,
			"fail_reason":   "",
			"finished_at":   nil,
			"next_retry_at": nil,
		})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return nil
		}
		requeued = true
		return s.releaseTaskReservations(ctx, []string{taskID}, ReservationReleased, now)
	})
	return requeued, err
}
