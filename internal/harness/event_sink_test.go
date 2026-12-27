// event_sink_test.go —— V14-d 事件持久化出口（#348）harness 侧契约：
// started/output/tool/finished 按序同步追加、taskID 透传、追加失败不阻断执行、
// 非任务执行（taskID 空）不持久化。
package harness

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/yi-nology/argus/internal/plugin"
)

type recordingSink struct {
	mu       sync.Mutex
	taskIDs  []string
	types    []string
	payload  [][]byte
	attempts int
	err      error
}

func (s *recordingSink) AppendExecEvent(_ context.Context, taskID, typ string, payload []byte, at time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.attempts++
	if s.err != nil {
		return s.err
	}
	s.taskIDs = append(s.taskIDs, taskID)
	s.types = append(s.types, typ)
	s.payload = append(s.payload, append([]byte(nil), payload...))
	return nil
}

func (s *recordingSink) snapshot() (taskIDs, types []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.taskIDs...), append([]string(nil), s.types...)
}

func scriptedStream() *typedStreamPlugin {
	return &typedStreamPlugin{
		fakePlugin: completedPlugin(),
		events: []Event{
			{Type: EventOutput, Payload: []byte("a")},
			{Type: EventTool, Payload: []byte("b")},
		},
	}
}

// 事件按 started → output → tool → finished 顺序同步追加到 sink，taskID 为任务 ID。
func TestEventSinkReceivesOrderedEvents(t *testing.T) {
	sink := &recordingSink{}
	h := FromPlugin(scriptedStream(), WithEventSink(sink))
	if _, err := h.Start(context.Background(), Request{
		ExecutionID: "ev-1", Task: plugin.Task{ID: "task-1", Kind: "code_review"},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Result(context.Background(), "ev-1"); err != nil {
		t.Fatal(err)
	}
	ids, types := sink.snapshot()
	wantTypes := []string{EventStarted, EventOutput, EventTool, EventFinished}
	if len(types) != len(wantTypes) {
		t.Fatalf("sink 事件数 = %d（%v），want %v", len(types), types, wantTypes)
	}
	for i, w := range wantTypes {
		if types[i] != w {
			t.Fatalf("sink 事件顺序 = %v, want %v", types, wantTypes)
		}
		if ids[i] != "task-1" {
			t.Fatalf("taskID 透传失真: %v", ids)
		}
	}
	// 进程内环仍是 Watch 权威：事件数与顺序一致。
	ring := collect(t, h, "ev-1", "")
	if len(ring) != len(wantTypes) {
		t.Fatalf("环内事件数 = %d, want %d", len(ring), len(wantTypes))
	}
}

// 追加失败只告警不阻断：执行照常完成，Watch 仍可读到环内事件，sink 确实被尝试。
func TestEventSinkFailureDoesNotBlockExecution(t *testing.T) {
	sink := &recordingSink{err: errors.New("db down")}
	h := FromPlugin(scriptedStream(), WithEventSink(sink))
	if _, err := h.Start(context.Background(), Request{
		ExecutionID: "ev-fail", Task: plugin.Task{ID: "task-fail", Kind: "code_review"},
	}); err != nil {
		t.Fatal(err)
	}
	res, err := h.Result(context.Background(), "ev-fail")
	if err != nil {
		t.Fatalf("持久化失败不得阻断执行: %v", err)
	}
	if res.Status != plugin.StatusCompleted {
		t.Fatalf("执行状态 = %q, want completed", res.Status)
	}
	ring := collect(t, h, "ev-fail", "")
	if len(ring) != 4 {
		t.Fatalf("环内事件应不丢失: %d", len(ring))
	}
	// 即使 sink 返回错误，也每条事件都尝试过追加（started/output/tool/finished）。
	sink.mu.Lock()
	defer sink.mu.Unlock()
	if sink.attempts != 4 {
		t.Fatalf("sink 尝试次数 = %d, want 4", sink.attempts)
	}
}

// 非任务执行（Task.ID 为空）不持久化：sink 零调用。
func TestEventSinkSkipsEmptyTaskID(t *testing.T) {
	sink := &recordingSink{}
	h := FromPlugin(scriptedStream(), WithEventSink(sink))
	if _, err := h.Start(context.Background(), Request{ExecutionID: "ev-no-task"}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Result(context.Background(), "ev-no-task"); err != nil {
		t.Fatal(err)
	}
	ids, types := sink.snapshot()
	if len(ids) != 0 || len(types) != 0 {
		t.Fatalf("空 taskID 不应持久化: ids=%v types=%v", ids, types)
	}
}
