package runner

import (
	"context"
	"testing"

	"github.com/yi-nology/argus/internal/storage"
)

// TestHandleRunFailureShutdownRequeuesWithoutAttempt 停机硬取消主动回队 pending：
// 不消耗 attempt（发布打断不再累计 3 次变死信），释放预留供下次领取重算。
func TestHandleRunFailureShutdownRequeuesWithoutAttempt(t *testing.T) {
	r, st := newCancelTestRunner(t)
	st.RunnerID = "pod-a"
	ctx := context.Background()
	task := storage.NewTask("code_review", "gitea", "acme", "app", "1")
	if err := st.CreateTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	claimed, ok, err := st.ClaimNextPending(ctx)
	if err != nil || !ok {
		t.Fatalf("claim ok=%v err=%v", ok, err)
	}

	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	r.handleRunFailure(canceled, claimed, nil, context.Canceled)

	got, err := st.GetTask(ctx, claimed.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != storage.StatusPending || got.RunnerID != "" {
		t.Fatalf("停机取消应回队 pending 并清 runner: status=%s runner=%q", got.Status, got.RunnerID)
	}
	if got.Attempt != claimed.Attempt {
		t.Fatalf("停机回队不得消耗 attempt: %d -> %d", claimed.Attempt, got.Attempt)
	}
	if got.FinishedAt != nil || got.NextRetryAt != nil || got.FailReason != "" {
		t.Fatalf("回队不应写终态字段: finished=%v next=%v reason=%q", got.FinishedAt, got.NextRetryAt, got.FailReason)
	}
}
