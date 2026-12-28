package runner

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"github.com/oekit/concurrency/async"

	"github.com/yi-nology/argus/internal/storage"
)

// supersedeWatchInterval 阶段中途接管检查周期（测试可缩短）。阶段边界由
// OnStage 立刻检查；本 watcher 兜底 R4 插件/长 ReAct 等单阶段长时间运行——
// PR 推新提交后最迟一个周期内取消阶段 ctx，避免继续消耗 tokens。
var supersedeWatchInterval = 30 * time.Second

// startSupersedeWatch 在后台周期检查同 PR 是否有更晚任务接管、执行租约是否
// 仍归本执行体；命中后置位对应标记并 cancel 阶段 ctx，返回幂等停止函数（不
// 泄漏 goroutine）。
//
// #375：失租（ErrExecLeaseLost）与「更晚任务接管」（ErrTaskSuperseded）同等
// 取消阶段 ctx——此前只处理后者，失租被吞后旧执行体继续做到决策简报/收尾
// （白做且刷派生噪声），且 ctx 已被 steer 取消却未置 leaseLostFlag，最终掉进
// ctx.Err 分支而非 exec_lease_lost 优雅退场。
func startSupersedeWatch(stageCtx context.Context, cancel context.CancelFunc, r *Runner,
	task *storage.Task, superseded, leaseLost *atomic.Bool) func() {
	stopCh := make(chan struct{})
	doneCh := make(chan struct{})
	async.GoSafeLabeled("argus.runner.supersede_watch", func() {
		defer close(doneCh)
		ticker := time.NewTicker(supersedeWatchInterval)
		defer ticker.Stop()
		for {
			select {
			case <-stopCh:
				return
			case <-stageCtx.Done():
				return
			case <-ticker.C:
				if superseded.Load() || leaseLost.Load() {
					return
				}
				err := r.checkCancelled(stageCtx, task)
				switch {
				case errors.Is(err, ErrExecLeaseLost):
					if leaseLost.CompareAndSwap(false, true) {
						cancel()
					}
					return
				case errors.Is(err, ErrTaskSuperseded):
					if superseded.CompareAndSwap(false, true) {
						cancel()
					}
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
