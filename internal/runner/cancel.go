// cancel.go —— 操作员终止的 runner 侧协作停机（#48）+ steer 吸收（T12）。
//
// 诚实边界：在途 LLM/工具调用无法强杀。取消只在下一个检查点生效；检查点之间
// 已经发生的平台写操作由既有 sideeffect 闸/幂等键兜底（重复执行会被 Key 级
// 重放/未知态挡住），不承诺「终止即零副作用」。
//
// steer（gakloop）：控制面终止同时触发**协作中止信号**——下游 ReAct/子代理
// 可用 gakloop.IsSteered 与「用户取消/进程停机」区分：被接管/被终止时应
// 保产续跑或干净收尾，而不是把摘要丢进 failed。
package runner

import (
	"context"
	"errors"

	"github.com/oekit/pkg/ctxscope"

	"github.com/yi-nology/argus/internal/gakloop"
	"github.com/yi-nology/argus/internal/storage"
)

// ErrTaskCancelled 控制面已受理终止。handleRunFailure 对它的唯一动作是记
// info 日志——终态已由控制面写入，rerun 侧不得再写终态/公告/安排重试。
var ErrTaskCancelled = errors.New("runner: 任务已被操作员终止")

// ErrTaskSuperseded 同 PR 已有更晚创建的正式任务接管审查（PR 推新提交等）：
// 旧任务在检查点提前终止落 stale，不再白跑完整审查（线上 !228 旧任务白烧
// 566 万 tokens 后仍被判 stale）。
var ErrTaskSuperseded = errors.New("runner: 任务已被同 PR 更晚任务接管")

// ErrExecLeaseLost 本执行体的任务执行租约已失效（V14-b 主动接管 / 失租过期）：
// 围栏点检查发现执行归属已转移。优雅退场（取消 + 尝试降级落 failed，终态写入
// 受 epoch 围栏保护 → 主动接管场景零外部写），不硬杀进程。
var ErrExecLeaseLost = errors.New("runner: 任务执行租约已失效（被接管或过期）")

// steerFireKey 协作中止触发器的 ctx 键（execute 注入）。
var steerFireKey = ctxscope.NewKey[context.CancelFunc]("argus/runner.steer_fire")

// withSteerFire 注入协作中止触发器。
func withSteerFire(ctx context.Context, fire context.CancelFunc) context.Context {
	return ctxscope.With(ctx, steerFireKey, fire)
}

// fireSteer 触发协作中止信号（未注入时 no-op）。
func fireSteer(ctx context.Context) {
	if f, ok := ctxscope.From(ctx, steerFireKey); ok && f != nil {
		f()
	}
}

// checkCancelled 只读任务终止标记：命中返回 ErrTaskCancelled。
//
// DB 错误 fail-open（记录 warn 后继续）：检查点是「尽快停」的协作优化，不是
// 正确性防线；把一次临时查询失败升级成任务失败会误伤正常执行。真正的正确性
// 由控制面的条件更新（status 已是 failed → runner 的 FinishTaskFenced 被围栏）
// 与 sideeffect 闸承担。
func (r *Runner) checkCancelled(ctx context.Context, task *storage.Task) error {
	requested, err := r.Store.TaskCancelRequested(ctx, task.ID)
	if err != nil {
		r.Log.Warn("argus.runner.cancel_check_failed", "task", task.ID, "error", err.Error())
		return nil
	}
	if requested {
		// steer 吸收：先发协作中止，再报终止——下游能区分「被终止」与「进程挂了」。
		fireSteer(ctx)
		return ErrTaskCancelled
	}
	// V14-b 接管/失租围栏点：执行租约仍归本执行体（holder + epoch 匹配且未过期）？
	// 主动接管后 holder 清空、epoch 前进；租约过期即失租——都先发协作中止再报
	// 失租（handleRunFailure 走优雅退场：终态写入被围栏拒绝，零外部写）。
	// 查询失败 fail-open（与终止检查同纪律：正确性由写面围栏承担）。
	if task.ExecEpoch > 0 && r.Store.RunnerID != "" {
		held, lerr := r.Store.ExecLeaseHeld(ctx, task.ID, r.Store.RunnerID, task.ExecEpoch)
		if lerr != nil {
			r.Log.Warn("argus.runner.exec_lease_check_failed", "task", task.ID, "error", lerr.Error())
		} else if !held {
			fireSteer(ctx)
			return ErrExecLeaseLost
		}
	}
	// 接管检查（与 poster staleness 门控同判据）：带 head 的在途任务若发现同 PR
	// 已存在更晚创建的正式任务，立刻返回 ErrTaskSuperseded 提前退出——这是协作
	// 优化不是正确性防线，查询失败 fail-open 继续跑，兜底仍由回帖前 staleness 门控。
	if task.HeadSHA == "" {
		return nil
	}
	newer, nerr := r.Store.HasNewerNonFailedTask(ctx, task.Platform, task.Owner, task.Repo, task.Number, task.ID, task.CreatedAt)
	if nerr != nil {
		r.Log.Warn("argus.runner.supersede_check_failed", "task", task.ID, "error", nerr.Error())
		return nil
	}
	if newer {
		return ErrTaskSuperseded
	}
	return nil
}

// classifyRunEnd 运行收尾的三分判据（gakloop.Classify 门面）：
// steered ≠ cancelled ≠ 失败。返回 log 用的 cause 字符串。
func classifyRunEnd(ctx context.Context, err error) string {
	cause, _ := gakloop.Classify(ctx, err)
	return cause.String()
}
