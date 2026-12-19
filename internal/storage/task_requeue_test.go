package storage

import (
	"context"
	"testing"
)

// TestRequeueInterruptedTask 停机主动回队：不递增 attempt、释放预留、条件围栏
// （错误 runner/epoch 或已被接管不得改写；发布打断不再累计成死信）。
func TestRequeueInterruptedTask(t *testing.T) {
	s := newLifecycleTestStore(t)
	ctx := context.Background()
	s.RunnerID = "pod-a"

	task := &Task{
		ID: "rq-1", Kind: "code_review", Platform: "gitea",
		Owner: "acme", Repo: "app", Number: "1", HeadSHA: "sha-1", Attempt: 1,
	}
	if err := s.CreateTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	claimed, ok, err := s.ClaimNextPending(ctx)
	if err != nil || !ok {
		t.Fatalf("claim ok=%v err=%v", ok, err)
	}
	if claimed.ExecEpoch <= 0 {
		t.Fatalf("claim 应授予 exec_epoch，got %d", claimed.ExecEpoch)
	}
	if _, err := s.ReserveRepoBudget(ctx, reserveIn(claimed.ID, 200, 1000, 1000)); err != nil {
		t.Fatalf("reserve: %v", err)
	}

	requeued, err := RequeueInterruptedTask(ctx, s, claimed.ID, "pod-a", claimed.ExecEpoch)
	if err != nil || !requeued {
		t.Fatalf("requeue = (%v, %v), want (true, nil)", requeued, err)
	}
	got, err := s.GetTask(ctx, claimed.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != StatusPending || got.RunnerID != "" || got.Attempt != 1 {
		t.Fatalf("回队状态不符: status=%s runner=%q attempt=%d", got.Status, got.RunnerID, got.Attempt)
	}
	if got.FinishedAt != nil || got.NextRetryAt != nil {
		t.Fatalf("回队不应写终态/重试计划: finished=%v next=%v", got.FinishedAt, got.NextRetryAt)
	}
	if row := getReservation(t, s, claimed.ID); row == nil || row.Status != ReservationReleased {
		t.Fatalf("回队应释放预留: %+v", row)
	}
	// 幂等：已回队再次调用返回 false。
	if again, err := RequeueInterruptedTask(ctx, s, claimed.ID, "pod-a", claimed.ExecEpoch); err != nil || again {
		t.Fatalf("重复回队 = (%v,%v), want (false,nil)", again, err)
	}

	// 已被另一实例接管（epoch 前进）→ 旧 runner 的回队请求必须被围栏拒绝。
	s.RunnerID = "pod-b"
	claimed2, ok, err := s.ClaimNextPending(ctx)
	if err != nil || !ok {
		t.Fatalf("reclaim ok=%v err=%v", ok, err)
	}
	if claimed2.ExecEpoch <= claimed.ExecEpoch {
		t.Fatalf("reclaim epoch 未递增: %d -> %d", claimed.ExecEpoch, claimed2.ExecEpoch)
	}
	stale, err := RequeueInterruptedTask(ctx, s, claimed.ID, "pod-a", claimed.ExecEpoch)
	if err != nil || stale {
		t.Fatalf("旧执行体回队 = (%v,%v), want (false,nil)", stale, err)
	}
	got2, _ := s.GetTask(ctx, claimed.ID)
	if got2.Status != StatusRunning || got2.RunnerID != "pod-b" {
		t.Fatalf("接管态被破坏: status=%s runner=%q", got2.Status, got2.RunnerID)
	}
}
