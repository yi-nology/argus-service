// ctxid.go —— 任务级 trace 根的上下文传递（D2）。
//
// HTTP 的 X-Trace-Id 是请求级的；一个任务跨 webhook/轮询/多次重试在 worker 里
// 执行，请求级 trace 串不起来。这里放一个「任务 trace 根」的 ctx 键：任务开跑
// 时生成一次，随之进入每条日志字段与每个阶段 span，成为排障时的唯一主线。
package plugin

import (
	"context"

	"github.com/oekit/pkg/ctxscope"
)

// taskTraceIDKey 任务 trace 根的类型化 ctx 键（命名空间防跨包碰撞）。
var taskTraceIDKey = ctxscope.NewKey[string]("argus/plugin.task_trace_id")

// WithTaskTraceID 把任务 trace 根注入 ctx（runner 在任务开跑时调用一次）。
func WithTaskTraceID(ctx context.Context, id string) context.Context {
	if id == "" {
		return ctx
	}
	return ctxscope.With(ctx, taskTraceIDKey, id)
}

// TaskTraceIDFromContext 取任务 trace 根；没有则空串（调用方按「不可用」处理）。
func TaskTraceIDFromContext(ctx context.Context) string {
	v, _ := ctxscope.From(ctx, taskTraceIDKey)
	return v
}
