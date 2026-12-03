package storage

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func newLifecycleTestStore(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "lifecycle.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

// TestResetRunningDeadLetterAtMaxAttempts 验证失联复位递增 attempt，
// 达到上限的毒任务直接转 failed 终态（next_retry_at=nil），阻断无限重启循环。
func TestResetRunningDeadLetterAtMaxAttempts(t *testing.T) {
	s := newLifecycleTestStore(t)
	ctx := context.Background()

	mkRunning := func(id string, attempt int) {
		task := &Task{
			ID: id, Kind: "code_review", Platform: "gitea",
			Owner: "acme", Repo: "app", Number: "1", HeadSHA: id,
			Status: StatusRunning, Attempt: attempt, RunnerID: "dead-pod",
		}
		if err := s.CreateTask(ctx, task); err != nil {
			t.Fatal(err)
		}
		if err := s.db.WithContext(ctx).Model(&Task{}).Where("id = ?", id).
			Updates(map[string]any{"status": StatusRunning, "attempt": attempt, "runner_id": "dead-pod"}).Error; err != nil {
			t.Fatal(err)
		}
	}
	mkRunning("poison-1", 2) // next=3 >= 3 -> 死信
	mkRunning("normal-1", 0) // next=1 < 3 -> 复位 pending

	requeued, dead, err := s.ResetRunningToPendingWithLimit(ctx, 0, 3)
	if err != nil {
		t.Fatalf("ResetRunningToPendingWithLimit: %v", err)
	}
	if requeued != 1 || dead != 1 {
		t.Fatalf("requeued=%d dead=%d, want 1/1", requeued, dead)
	}

	poison, err := s.GetTask(ctx, "poison-1")
	if err != nil {
		t.Fatal(err)
	}
	if poison.Status != StatusFailed || poison.Attempt != 3 || poison.NextRetryAt != nil {
		t.Fatalf("毒任务未正确死信: status=%s attempt=%d next_retry=%v", poison.Status, poison.Attempt, poison.NextRetryAt)
	}
	if !strings.Contains(poison.FailReason, "停止自动重试") {
		t.Fatalf("死信缺少可读排障文案: %q", poison.FailReason)
	}

	normal, err := s.GetTask(ctx, "normal-1")
	if err != nil {
		t.Fatal(err)
	}
	if normal.Status != StatusPending || normal.Attempt != 1 || normal.RunnerID != "" {
		t.Fatalf("健康中断任务未正确复位: status=%s attempt=%d runner=%q", normal.Status, normal.Attempt, normal.RunnerID)
	}
}

// TestFinishTaskFencedWithOptsNoRetry 验证 NoRetry=true 落 failed 但不排期重试。
func TestFinishTaskFencedWithOptsNoRetry(t *testing.T) {
	s := newLifecycleTestStore(t)
	s.RunnerID = "pod-a"
	ctx := context.Background()

	task := &Task{ID: "nr-1", Kind: "code_review", Platform: "gitea", Owner: "acme", Repo: "app", Number: "2"}
	if err := s.CreateTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := s.ClaimNextPending(ctx); err != nil || !ok {
		t.Fatalf("claim failed: ok=%v err=%v", ok, err)
	}

	fenced, err := s.FinishTaskFencedWithOpts(ctx, "nr-1", StatusFailed, "", "", "",
		"预算已耗尽", 0, 0, FinishOptions{NoRetry: true})
	if err != nil || fenced {
		t.Fatalf("FinishTaskFencedWithOpts: fenced=%v err=%v", fenced, err)
	}
	got, err := s.GetTask(ctx, "nr-1")
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != StatusFailed || got.Attempt != 1 || got.NextRetryAt != nil {
		t.Fatalf("NoRetry 失败不应排期重试: status=%s attempt=%d next=%v", got.Status, got.Attempt, got.NextRetryAt)
	}
	n, err := s.ResetFailedForRetry(ctx, 5, time.Now().Add(2*time.Hour))
	if err != nil || n != 0 {
		t.Fatalf("NoRetry 任务不应被 ResetFailedForRetry 复活: n=%d err=%v", n, err)
	}
}
