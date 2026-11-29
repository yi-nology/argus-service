// store_impl_task_update.go —— 任务行局部字段回写的包级实现
//（转发壳见 task_update.go；Store 只留一行转发，实质方法数受门禁阈值约束）。

package storage

import (
	"context"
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

// setTaskDryRun 的包级实现（G6）。只允许在任务尚未终态时改——跑到一半再切成
// dry-run 没意义，还会让「为什么没回帖」的归因混乱。HTTP 创建面带 dry_run 需要
// IDL 加字段（hz 再生成有剥掉手写中间件的前科，刻意不在本轮动 IDL）；当前入口是
// eval harness / CLI 直接调 Store 方法。
func setTaskDryRun(s *Store, ctx context.Context, taskID string, dryRun bool) error {
	res := s.db.WithContext(ctx).Model(&Task{}).
		Where("id = ? AND status IN ?", taskID, []string{StatusPending, StatusRunning}).
		Update("dry_run", dryRun)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return fmt.Errorf("task %s 不可切换 dry_run（不存在或已终态）", taskID)
	}
	return nil
}
