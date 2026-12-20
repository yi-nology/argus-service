package runner

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/oekit/logx"

	"github.com/yi-nology/argus/internal/storage"
)

func TestPushPrecheckPersistsSkippedStaleOnCancelledContext(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "fixpush_cancel.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	task := storage.NewTask("code_review", "github", "acme", "app", "5")
	task.Status = storage.StatusRunning
	if err := st.CreateTask(context.Background(), task); err != nil {
		t.Fatal(err)
	}
	r := &Runner{Store: st, Log: logx.Nop()}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if pushPrecheck(r, ctx, task, "direct") {
		t.Fatal("已取消 ctx 应返回 false")
	}
	got, err := st.GetTask(context.Background(), task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.FixStatus != "skipped_stale" {
		t.Fatalf("ctx 取消后仍应持久化 skipped_stale, got %q", got.FixStatus)
	}
}
