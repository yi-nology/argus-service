// runner_exec_fence.go —— V14-c runner 侧执行围栏注入（#347）。
//
// 任务执行全程的 ctx 同时承载租户归属与执行围栏 (task_id, exec_epoch)：副作用
// 闸据此把执行意图锚到本次执行，epoch 易主后被拒而非降级。
package runner

import (
	"context"

	"github.com/yi-nology/argus/internal/storage"
	"github.com/yi-nology/argus/internal/tenant"
)

// withTaskExecContext 注入租户归属 + 执行围栏（epoch 为领取时写入的 exec_epoch）。
func withTaskExecContext(ctx context.Context, task *storage.Task) context.Context {
	ctx = tenant.NewContext(ctx, task.TenantID)
	return storage.WithExecFence(ctx, storage.ExecFence{TaskID: task.ID, Epoch: task.ExecEpoch})
}
