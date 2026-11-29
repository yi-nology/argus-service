// store_impl_task_update.go —— 任务行局部字段回写的包级实现
//（转发壳见 task_update.go；Store 只留一行转发，实质方法数受门禁阈值约束）。

package storage

import (
	"context"
	"errors"
	"fmt"
)

// updateTaskTraceID 的包级实现。
func updateTaskTraceID(s *Store, ctx context.Context, taskID, traceID string) error {
	if traceID == "" {
		return nil
	}
	return s.db.WithContext(ctx).Model(&Task{}).
		Where("id = ? AND (trace_id IS NULL OR trace_id = '')", taskID).
		Update("trace_id", traceID).Error
}

// ErrTaskNotToggleable 任务当前状态不接受评测模式切换（不存在或已终态——
// 跑到一半再切成 dry-run 没意义，还会让「为什么没回帖」的归因混乱）。
var ErrTaskNotToggleable = errors.New("storage: 任务当前状态不可切换评测模式")

// setTaskDryRun 的包级实现（G6）。只允许在任务尚未终态时改——跑到一半再切成
// dry-run 没意义，还会让「为什么没回帖」的归因混乱。HTTP 创建面带 dry_run 走
// CreateTaskDirect 原子落列（建任务即带上，后补会与 runner 抢跑）；本方法是
// 控制面切换入口（pending/running 间切）与 eval harness 的兜底入口。
func setTaskDryRun(s *Store, ctx context.Context, taskID string, dryRun bool) error {
	res := s.db.WithContext(ctx).Model(&Task{}).
		Where("id = ? AND status IN ?", taskID, []string{StatusPending, StatusRunning}).
		Update("dry_run", dryRun)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return fmt.Errorf("task %s 不可切换 dry_run（不存在或已终态）: %w", taskID, ErrTaskNotToggleable)
	}
	return nil
}
