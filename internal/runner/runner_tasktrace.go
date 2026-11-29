// runner_tasktrace.go —— 任务级 trace 根（D2）。

package runner

import (
	"context"
	"crypto/rand"
	"encoding/hex"

	"github.com/yi-nology/argus/internal/plugin"
	"github.com/yi-nology/argus/internal/storage"
)

// ensureTaskTrace 任务级 trace 根（D2）：Task.TraceID 为空则铸一个并回写，
// 已有则原样复用（跨重试稳定）。生成失败不阻断执行——trace 是排障辅助，
// 不是业务前置条件，回退成「用任务 ID 当主线」。
func ensureTaskTrace(ctx context.Context, r *Runner, task *storage.Task) context.Context {
	traceID := task.TraceID
	if traceID == "" {
		var b [16]byte
		if _, err := rand.Read(b[:]); err == nil {
			traceID = "tr-" + hex.EncodeToString(b[:])
			task.TraceID = traceID
			// 回写失败只留痕不阻断（下一轮执行会重试生成）。
			if uerr := r.Store.UpdateTaskTraceID(ctx, task.ID, traceID); uerr != nil {
				r.Log.Warn("argus.task.trace_persist_failed", "task_id", task.ID, "error", uerr.Error())
			}
		}
	}
	if traceID == "" {
		traceID = task.ID // 兜底：至少有一条主线可查
	}
	return plugin.WithTaskTraceID(ctx, traceID)
}
