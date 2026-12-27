// exec_fence.go —— 执行围栏 ctx 载体（V14-c epoch × Intent，#347）。
//
// 执行体在租约领取后把 (task_id, exec_epoch) 注入 ctx；副作用存储层在授予
// 执行意图时把 epoch 落到 side_effects.epoch（Prepare/Acquire），并在
// Confirm（Renew）/Commit（Complete）时校验 epoch 未易主——主动接管或重领
// 后 epoch 前进，僵尸执行体被拒（ErrFenceStale → kernel ErrLeaseLost，effect.Do
// 不降级直通），而不是绕闸施加。
package storage

import (
	"context"

	"github.com/oekit/pkg/ctxscope"
)

// ExecFence 当前执行体的执行围栏：任务 ID + 执行 epoch。
type ExecFence struct {
	TaskID string
	Epoch  int64
}

var execFenceKey = ctxscope.NewKey[ExecFence]("argus/storage.exec_fence")

// WithExecFence 注入执行围栏（runner 执行面装配；无围栏路径 epoch 记 0 兼容）。
func WithExecFence(ctx context.Context, f ExecFence) context.Context {
	return ctxscope.With(ctx, execFenceKey, f)
}

// ExecFenceFromContext 取执行围栏；未注入返回零值 false。
func ExecFenceFromContext(ctx context.Context) (ExecFence, bool) {
	return ctxscope.From(ctx, execFenceKey)
}
