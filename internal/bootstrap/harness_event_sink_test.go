// harness_event_sink_test.go —— V14-d 事件持久化出口装配（#348）：
// append 落 exec_events；失败只告警不向调用方断言（harness 侧忽略错误）。
package bootstrap

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/oekit/logx"

	"github.com/yi-nology/argus/internal/storage"
)

func TestHarnessEventSinkAppendsExecEvents(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "sink.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	sink := newHarnessEventSink(st, logx.Nop())
	if sink == nil {
		t.Fatal("store 非空应装配 sink")
	}
	ctx := context.Background()
	if err := sink.AppendExecEvent(ctx, "task-sink", "started", nil, time.Now()); err != nil {
		t.Fatalf("AppendExecEvent: %v", err)
	}
	if err := sink.AppendExecEvent(ctx, "task-sink", "finished", nil, time.Now()); err != nil {
		t.Fatalf("AppendExecEvent: %v", err)
	}
	rows, dropped, err := st.ExecEventsAfter(ctx, "task-sink", 0, 0)
	if err != nil || dropped != 0 || len(rows) != 2 || rows[0].Type != "started" || rows[1].Type != "finished" {
		t.Fatalf("落库失真: rows=%+v dropped=%d err=%v", rows, dropped, err)
	}
	if newHarnessEventSink(nil, logx.Nop()) != nil {
		t.Fatal("nil store 应返回 nil sink（不持久化）")
	}
}

func TestHarnessEventSinkFailureReturnsError(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "sink-fail.db"))
	if err != nil {
		t.Fatal(err)
	}
	sink := newHarnessEventSink(st, logx.Nop())
	_ = st.Close() // 模拟存储不可用：告警由 sink 记，错误上抛给 harness 忽略
	if err := sink.AppendExecEvent(context.Background(), "task-x", "started", nil, time.Now()); err == nil {
		t.Fatal("存储关闭应返回错误（harness 侧忽略，不阻断执行）")
	}
}
