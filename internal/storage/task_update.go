// task_update.go —— 任务行局部字段回写（D2/G6）的 Store 转发壳。

package storage

import "context"

// UpdateTaskTraceID 回写任务级 trace 根（D2）。幂等：已有值不覆盖（跨重试稳定）。
func (s *Store) UpdateTaskTraceID(ctx context.Context, taskID, traceID string) error {
	return updateTaskTraceID(s, ctx, taskID, traceID)
}

// SetTaskDryRun 置/清任务评测模式（G6）。详见 setTaskDryRun 的语义注释。
func (s *Store) SetTaskDryRun(ctx context.Context, taskID string, dryRun bool) error {
	return setTaskDryRun(s, ctx, taskID, dryRun)
}
