// events_replay_internal_test.go —— R5 SSE 游标回放取数面（biz 层薄壳）：
// 基线/游标收敛、delta 过滤、按 token 授权面过滤、nil store 降级。
package argus

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/yi-nology/argus/internal/progress"
	"github.com/yi-nology/argus/internal/storage"
)

func allowAllEvents(context.Context, string, string, string, string) bool { return true }

func TestSSEReplayStartAndWindow(t *testing.T) {
	store, err := storage.Open(filepath.Join(t.TempDir(), "sse-replay.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	ctx := context.Background()

	id1, err := store.AppendOutboxEvent(ctx, progress.Event{
		ID: "e1", Type: progress.EventTaskCreated, TaskID: "t1", Repo: "r",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.AppendOutboxEvent(ctx, progress.Event{
		ID: "e2", Type: progress.EventAgentDelta, TaskID: "t1", Delta: "x",
	}); err != nil {
		t.Fatal(err)
	}
	id3, err := store.AppendOutboxEvent(ctx, progress.Event{
		ID: "e3", Type: progress.EventTaskFinished, TaskID: "t1", Status: "done",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !(id1 < id3) {
		t.Fatalf("outbox 行 ID 应单调递增: id1=%d id3=%d", id1, id3)
	}

	// 首次连接（无游标）：不回放历史，游标从 0 起接受实时帧（订阅先于取基线，
	// 收敛到最大 ID 会跳过窗口内新事件）。
	if after, replay := sseReplayStart(ctx, store, 0); replay || after != 0 {
		t.Fatalf("无游标应 live-only: after=%d replay=%v want 0,false", after, replay)
	}
	// 合法游标：从游标处回放。
	if after, replay := sseReplayStart(ctx, store, id1); !replay || after != id1 {
		t.Fatalf("合法游标应回放: after=%d replay=%v want %d,true", after, replay, id1)
	}
	// 越界游标（outbox 重建/跨环境）：收敛到当前最大 ID，避免实时帧被永久跳过。
	if after, replay := sseReplayStart(ctx, store, id3+99); replay || after != id3 {
		t.Fatalf("越界游标应收敛: after=%d replay=%v want %d,false", after, replay, id3)
	}
	// 无 outbox 面：live-only，游标保持调用方值（无上界可钳）。
	if after, replay := sseReplayStart(ctx, nil, 7); replay || after != 0 {
		t.Fatalf("nil store 应 live-only: after=%d replay=%v", after, replay)
	}

	// 游标窗口：delta 过滤 + 授权面过滤。
	fn := sseReplayOutbox(store, allowAllEvents)
	evs := fn(ctx, id1)
	if len(evs) != 1 || evs[0].ID != id3 || evs[0].Type != progress.EventTaskFinished {
		t.Fatalf("回放窗口应只含 id3 状态事件: %+v", evs)
	}
	denyAll := func(context.Context, string, string, string, string) bool { return false }
	if evs := sseReplayOutbox(store, denyAll)(ctx, id1); len(evs) != 0 {
		t.Fatalf("无权事件不得回放: %+v", evs)
	}
	// ctx 已取消（客户端已断开）时回放不得再查库/产出事件。
	cancelCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if evs := sseReplayOutbox(store, allowAllEvents)(cancelCtx, id1); len(evs) != 0 {
		t.Fatalf("取消 ctx 不应回放任何事件: %+v", evs)
	}
}
