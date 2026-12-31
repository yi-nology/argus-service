// runner_exec_renew.go —— 执行体自保续期与活跃登记（#366）。
//
// 不把心跳/执行租约续期完全寄托在 worker 池的在途集合：上游池按 taskID 去重，
// 同进程重叠执行时先退出者会摘除续期登记；且池的续期不区分 epoch。执行体在
// 自己生命周期内周期性续「本执行仍持有」的租约，只续 held 的租约、失租即停。
package runner

import (
	"context"
	"sync"
	"time"

	"github.com/oekit/concurrency/async"

	"github.com/yi-nology/argus/internal/storage"
)

// execLeaseRenewInterval 执行体自保续期周期（ExecLeaseTTL/3，与
// storage/exec_lease.go 的 TTL 余量口径一致）。var 便于用例压到毫秒级，
// 除测试外无人改。
var execLeaseRenewInterval = storage.ExecLeaseTTL / 3

// execLeaseRenewTimeout 单次续期调用限时（DB 挂死不能拖住续期循环）。
const execLeaseRenewTimeout = 5 * time.Second

// enterTaskExecution 登记本进程任务执行体（#366 同进程重领避让），返回释放
// 函数：ClaimNextPending 排除仍被本进程执行体占用的 taskID，接管后旧执行体
// 未退场前同进程不重领，留给其它副本或等旧执行体退场。
func enterTaskExecution(r *Runner, task *storage.Task) func() {
	if r == nil || r.Store == nil || task == nil {
		return func() {}
	}
	storage.BeginTaskExecution(r.Store, task.ID)
	return func() { storage.EndTaskExecution(r.Store, task.ID) }
}

// startExecLeaseRenewer 为单个执行体启动自保续期循环（#366）：执行体在自己的
// 生命周期内周期调用 RenewExecLease 续心跳与执行租约。
//
// 只在仍持有本执行 epoch 的租约时续：RenewExecLease 返回 held=false（被接管 /
// epoch 前进 / 租约过期）即停止循环，不续死租。execute 返回时调用返回的 stop
// （幂等，取消并等循环退出，不泄漏 goroutine）。
func startExecLeaseRenewer(r *Runner, ctx context.Context, task *storage.Task) func() {
	if r == nil || r.Store == nil || r.Store.RunnerID == "" || task == nil || task.ExecEpoch <= 0 {
		return func() {}
	}
	stopCh := make(chan struct{})
	doneCh := make(chan struct{})
	async.GoSafeLabeled("argus.runner.exec_lease_renew", func() {
		defer close(doneCh)
		ticker := time.NewTicker(execLeaseRenewInterval)
		defer ticker.Stop()
		for {
			select {
			case <-stopCh:
				return
			case <-ctx.Done():
				return
			case <-ticker.C:
				cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), execLeaseRenewTimeout)
				held, err := storage.RenewExecLease(cctx, r.Store, task.ID, task.ExecEpoch)
				cancel()
				if err != nil {
					r.Log.Warn("argus.runner.exec_lease_renew_failed", "task", task.ID,
						"epoch", task.ExecEpoch, "error", err.Error())
					continue
				}
				if !held {
					// 终态写入会释放执行租约：释放后的收尾旁路（check/marker/sink）
					// 仍在执行，此时 !held 不代表失租——任务已终态，静默退出，
					// 不得 fireSteer 取消收尾（否则成功审查的完成标记/检查面被静默吞）。
					if t, gerr := r.Store.GetTask(context.WithoutCancel(ctx), task.ID); gerr == nil && t != nil {
						switch t.Status {
						case storage.StatusDone, storage.StatusFailed, storage.StatusStale:
							r.Log.Info("argus.runner.exec_lease_renew_done", "task", task.ID, "status", t.Status)
							return
						}
					}
					// 失租（被接管/epoch 前进/租约过期）：立即停止自保续期，不续死租。
					// #375：同时主动触发协作中止（cause=exec_lease_lost）——不再等
					// 下一个围栏点才退场，期间不做决策简报/标记回帖等白工；随后
					// 由失租兜底判据走 ErrExecLeaseLost 优雅退场（exec_lease_lost/finish_fenced）。
					r.Log.Warn("argus.runner.exec_lease_renew_stopped", "task", task.ID,
						"epoch", task.ExecEpoch, "cause", "exec_lease_lost",
						"action", "已失租，停止自保续期并触发协作中止")
					fireSteer(ctx, ErrExecLeaseLost)
					return
				}
			}
		}
	})
	var once sync.Once
	return func() {
		once.Do(func() {
			close(stopCh)
			<-doneCh
		})
	}
}
