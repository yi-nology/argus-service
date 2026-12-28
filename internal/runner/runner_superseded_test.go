package runner

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yi-nology/argus/internal/storage"
)

// TestCheckCancelledSupersededByNewerTask 同 PR 更晚任务出现后，旧任务在检查点
// 返回 ErrTaskSuperseded，不再白跑完整审查（线上 !228 旧任务白烧 566 万 tokens）。
func TestCheckCancelledSupersededByNewerTask(t *testing.T) {
	r, st := newCancelTestRunner(t)
	ctx := context.Background()
	old := storage.NewTask("requirement_compliance", "gitea", "acme", "app", "7")
	old.HeadSHA = "sha-old"
	if err := st.CreateTask(ctx, old); err != nil {
		t.Fatal(err)
	}
	time.Sleep(15 * time.Millisecond)
	newer := storage.NewTask("requirement_compliance", "gitea", "acme", "app", "7")
	newer.HeadSHA = "sha-new"
	if err := st.CreateTask(ctx, newer); err != nil {
		t.Fatal(err)
	}
	oldRow, err := st.GetTask(ctx, old.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.checkCancelled(ctx, oldRow); !errors.Is(err, ErrTaskSuperseded) {
		t.Fatalf("应返回 ErrTaskSuperseded，got %v", err)
	}
	// 最新任务自身不受影响（没有更晚任务）。
	newRow, _ := st.GetTask(ctx, newer.ID)
	if err := r.checkCancelled(ctx, newRow); err != nil {
		t.Fatalf("最新任务不应被接管: %v", err)
	}
}

// TestHandleRunFailureSupersededMarksStale 提前接管终止落 stale 终态（不排期重试），
// 保留已消耗 tokens 记账。
func TestHandleRunFailureSupersededMarksStale(t *testing.T) {
	r, st := newCancelTestRunner(t)
	st.RunnerID = "pod-a"
	ctx := context.Background()
	task := storage.NewTask("requirement_compliance", "gitea", "acme", "app", "8")
	task.HeadSHA = "sha-old"
	if err := st.CreateTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	claimed, ok, err := st.ClaimNextPending(ctx)
	if err != nil || !ok {
		t.Fatalf("claim ok=%v err=%v", ok, err)
	}
	r.handleRunFailure(ctx, claimed, nil, fmt.Errorf("x: %w", ErrTaskSuperseded))
	got, err := st.GetTask(ctx, claimed.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != storage.StatusStale {
		t.Fatalf("status=%q want stale", got.Status)
	}
	if !strings.Contains(got.FailReason, "更晚") || got.FinishedAt == nil || got.NextRetryAt != nil {
		t.Fatalf("接管终态字段不符: reason=%q finished=%v next=%v", got.FailReason, got.FinishedAt, got.NextRetryAt)
	}
}

// TestSupersedeWatchCancelsMidStage 阶段中途（如 R4 插件长跑）也需周期检查接管，
// 发现同 PR 更晚任务后取消阶段 ctx，避免剩余 token 白烧。
func TestSupersedeWatchCancelsMidStage(t *testing.T) {
	oldInterval := supersedeWatchInterval
	supersedeWatchInterval = 5 * time.Millisecond
	t.Cleanup(func() { supersedeWatchInterval = oldInterval })

	r, st := newCancelTestRunner(t)
	ctx := context.Background()
	old := storage.NewTask("requirement_compliance", "gitea", "acme", "app", "9")
	old.HeadSHA = "sha-old"
	if err := st.CreateTask(ctx, old); err != nil {
		t.Fatal(err)
	}
	time.Sleep(15 * time.Millisecond)
	newer := storage.NewTask("requirement_compliance", "gitea", "acme", "app", "9")
	newer.HeadSHA = "sha-new"
	if err := st.CreateTask(ctx, newer); err != nil {
		t.Fatal(err)
	}
	oldRow, err := st.GetTask(ctx, old.ID)
	if err != nil {
		t.Fatal(err)
	}
	stageCtx, cancel := context.WithCancel(ctx)
	var superseded, leaseLost atomic.Bool
	stop := startSupersedeWatch(stageCtx, cancel, r, oldRow, &superseded, &leaseLost)
	defer stop()
	select {
	case <-stageCtx.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("watcher 未在接管后取消阶段 ctx")
	}
	if !superseded.Load() {
		t.Fatal("superseded 未置位")
	}
}
