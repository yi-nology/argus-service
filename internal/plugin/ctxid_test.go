// ctxid_test.go —— 任务级 trace 根的 ctx 传递（D2）。

package plugin

import (
	"context"
	"testing"
)

func TestTaskTraceIDContext(t *testing.T) {
	// 空值不注入（保持 ctx 干净）
	ctx := WithTaskTraceID(context.Background(), "")
	if got := TaskTraceIDFromContext(ctx); got != "" {
		t.Fatalf("空 trace id 不应注入，got %q", got)
	}
	// 注入后可取回
	ctx = WithTaskTraceID(context.Background(), "tr-abc")
	if got := TaskTraceIDFromContext(ctx); got != "tr-abc" {
		t.Fatalf("got %q，期望 tr-abc", got)
	}
	// 无值 ctx 返回空串（调用方按「不可用」处理）
	if got := TaskTraceIDFromContext(context.Background()); got != "" {
		t.Fatalf("无值应返回空串，got %q", got)
	}
}
