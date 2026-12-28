// runner_lease_lost.go —— V14-b 失租/被接管的优雅退场（不硬杀进程）。
//
// 围栏点（checkCancelled）发现执行租约失效后走到这里：不发公告、不投 webhook、
// 不记终态指标——终态写入只经 FinishTaskFencedWithOpts（status + runner_id +
// exec_epoch 条件更新）。主动接管场景任务已回 pending 且 epoch 前进，本次写入
// 必然 fenced（零外部写）；单纯租约过期且未被接管时落 failed（退避后由接管方重跑）。
package runner

import (
	"context"
	"errors"

	"github.com/oagentkit/llm"

	"github.com/yi-nology/argus/internal/storage"
)

// execLeaseLostReason 失租退场 failed 原因（仅任务仍归本执行体时才会落库）。
const execLeaseLostReason = "执行权已转移（主动接管或租约过期），本执行体优雅退场；任务将由接管方重跑"

// handleLeaseLostIfNeeded 失租分派：命中 ErrExecLeaseLost 则走优雅退场并返回 true
// （handleRunFailure 早退，不再落 ErrTaskSuperseded/ctx.Err 分派）。
func handleLeaseLostIfNeeded(r *Runner, ctx context.Context, task *storage.Task, budget *llm.Budget, runErr error) bool {
	if !errors.Is(runErr, ErrExecLeaseLost) {
		return false
	}
	handleExecLeaseLost(r, ctx, task, budget)
	return true
}

// leaseLost 本执行体的执行租约是否已失效（#366 兜底判据）：只读 ExecLeaseHeld。
// 查询失败 fail-open 返回 false（与 checkCancelled 同纪律：正确性由写面围栏
// 承担，这里只决定观测/收口走哪条路）；ctx 可能已被 steer 取消，查询用
// WithoutCancel。
func leaseLost(r *Runner, ctx context.Context, task *storage.Task) bool {
	if r == nil || r.Store == nil || task == nil || task.ExecEpoch <= 0 || r.Store.RunnerID == "" {
		return false
	}
	qctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cancelQueryTimeout)
	defer cancel()
	held, err := r.Store.ExecLeaseHeld(qctx, task.ID, r.Store.RunnerID, task.ExecEpoch)
	if err != nil {
		r.Log.Warn("argus.runner.exec_lease_check_failed", "task", task.ID, "error", err.Error())
		return false
	}
	return !held
}

// handleLeaseLostAfterRun 运行中被接管后旧执行体的统一收口（#366）：runErr 未
// 透出 ErrExecLeaseLost（下游在途调用被 steer 协作中止吞成 steer/ctx 取消错误）
// 时以「执行租约是否仍归本执行体」兜底判定——失租一律走 exec_lease_lost /
// finish_fenced，不再掉进 steered 词表或 ctx.Err 回队分支。返回 true 表示已收口。
func handleLeaseLostAfterRun(r *Runner, ctx context.Context, task *storage.Task, budget *llm.Budget) bool {
	if !leaseLost(r, ctx, task) {
		return false
	}
	handleExecLeaseLost(r, ctx, task, budget)
	return true
}

// handleExecLeaseLost 失租退场的收口：只做带围栏的 failed 降级写入（可被围栏拒绝）。
// 接管场景的取消原因独立记为 exec_lease_lost，与 steered 词表区分（#366）。
func handleExecLeaseLost(r *Runner, ctx context.Context, task *storage.Task, budget *llm.Budget) {
	used := 0
	if budget != nil {
		used = budget.Used()
	}
	r.Log.Warn("argus.runner.exec_lease_lost", "task", task.ID, "epoch", task.ExecEpoch,
		"cause", "exec_lease_lost",
		"action", "优雅退场（取消 + 尝试降级 failed；写面受 epoch 围栏保护）")
	fenced, err := r.Store.FinishTaskFencedWithOpts(context.WithoutCancel(ctx), task.ID, storage.StatusFailed,
		"", "", "", execLeaseLostReason, used, 0,
		storage.FinishOptions{ExecEpoch: task.ExecEpoch})
	if err != nil {
		r.Log.Warn("argus.runner.exec_lease_lost_finish_failed", "task", task.ID, "error", err.Error())
		return
	}
	if fenced {
		r.Log.Warn("argus.runner.finish_fenced", "task", task.ID,
			"hint", "执行权已转移（接管），失租终态写入被 epoch 围栏拒绝（零外部写）")
	}
}
