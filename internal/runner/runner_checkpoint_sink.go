// runner_checkpoint_sink.go —— 阶段产物 checkpoint 落库钩子（#375 从
// buildPluginTask 内联闭包抽出，便于独立验证取消后仍能落盘）。

package runner

import (
	"context"
	"time"

	"github.com/yi-nology/argus/internal/storage"
)

// checkpointSaveTimeout 单次阶段产物落库限时（独立短超时，不随任务 ctx 取消）。
const checkpointSaveTimeout = 5 * time.Second

// checkpointSink 阶段产物落库钩子：R1/R2 每完成一步即持久化（失败只告警——
// checkpoint 缺失只影响重试成本，不影响正确性）。
//
// #375：checkpoint 本就是写给接管方复用的，语义上应在取消之后仍能完成——用
// context.WithoutCancel 保留租户/trace 值但脱离任务级取消，再套独立短超时；
// 此前用已取消 ctx 落库导致失租退场最后一次阶段进度丢失（checkpoint_save_failed:
// context canceled）。
func checkpointSink(r *Runner, ctx context.Context, task *storage.Task) func(map[string]string) {
	return func(arts map[string]string) {
		saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), checkpointSaveTimeout)
		defer cancel()
		if err := r.Store.MergeTaskStageArtifacts(saveCtx, task.ID, arts); err != nil {
			r.Log.Warn("argus.runner.checkpoint_save_failed", "task", task.ID, "error", err.Error())
		}
	}
}
