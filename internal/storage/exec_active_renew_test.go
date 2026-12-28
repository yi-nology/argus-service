// exec_active_renew_test.go —— #366 存储面回归：同进程重领避让、执行体自保续期、
// 接管后死信原因如实。
package storage

import (
	"context"
	"testing"
	"time"
)

// TestClaimNextPendingSkipsInProcessActiveTask 本进程仍有执行体未退场的任务
// 不参与本轮认领（引用计数减到 0 才放行），避免接管后同进程立即重领造成重叠。
func TestClaimNextPendingSkipsInProcessActiveTask(t *testing.T) {
	s := openTestStore(t)
	s.RunnerID = "runner-a"
	ctx := context.Background()
	for _, id := range []string{"act-1", "act-2"} {
		task := pendingTask(id)
		task.HeadSHA = id
		mustCreate(t, s, task)
	}

	BeginTaskExecution(s, "act-1")
	BeginTaskExecution(s, "act-1") // 重叠执行体引用计数 +2

	first, ok, err := s.ClaimNextPending(ctx)
	if err != nil || !ok {
		t.Fatalf("claim other: ok=%v err=%v", ok, err)
	}
	if first.ID != "act-2" {
		t.Fatalf("应跳过本进程活跃任务 act-1，实际领取 %s", first.ID)
	}
	if _, ok, err := s.ClaimNextPending(ctx); err != nil || ok {
		t.Fatalf("本进程活跃任务仍不得被认领: ok=%v err=%v", ok, err)
	}

	EndTaskExecution(s, "act-1") // 引用计数 2→1：仍活跃
	if _, ok, err := s.ClaimNextPending(ctx); err != nil || ok {
		t.Fatalf("引用计数未归零仍不得认领: ok=%v err=%v", ok, err)
	}
	EndTaskExecution(s, "act-1") // 归零：放行
	got, ok, err := s.ClaimNextPending(ctx)
	if err != nil || !ok || got.ID != "act-1" {
		t.Fatalf("旧执行体退场后应可认领 act-1: ok=%v err=%v task=%+v", ok, err, got)
	}
}

// TestRenewExecLeaseHeldOnlyRenewsOwnEpoch 自保续期只续「仍持有本 epoch 的租约」：
// 续期推进 expires_at 并续任务心跳；接管/过期/epoch 前进后一律 held=false 不续。
func TestRenewExecLeaseHeldOnlyRenewsOwnEpoch(t *testing.T) {
	s := openTestStore(t)
	s.RunnerID = "runner-a"
	ctx := context.Background()
	task := mustClaim(t, s, "rn-1")
	if task.ExecEpoch != 1 {
		t.Fatalf("epoch = %d, want 1", task.ExecEpoch)
	}
	before := leaseOf(t, s, "rn-1").ExpiresAt
	if err := s.db.Model(&Task{}).Where("id = ?", "rn-1").
		Update("heartbeat_at", time.Now().Add(-time.Minute)).Error; err != nil {
		t.Fatal(err)
	}
	time.Sleep(5 * time.Millisecond)

	held, err := RenewExecLease(ctx, s, "rn-1", task.ExecEpoch)
	if err != nil || !held {
		t.Fatalf("持租续期应成功: held=%v err=%v", held, err)
	}
	if after := leaseOf(t, s, "rn-1").ExpiresAt; !after.After(before) {
		t.Fatalf("续期应推进 expires_at: %v → %v", before, after)
	}
	row, err := s.GetTask(ctx, "rn-1")
	if err != nil {
		t.Fatal(err)
	}
	if row.HeartbeatAt == nil || time.Since(*row.HeartbeatAt) > 30*time.Second {
		t.Fatalf("自保续期应同时续任务心跳: heartbeat_at=%v", row.HeartbeatAt)
	}

	// 接管后旧执行体失租：不续。
	if _, err := s.TaskHandoff(ctx, "rn-1", "", "ops"); err != nil {
		t.Fatalf("TaskHandoff: %v", err)
	}
	expired := leaseOf(t, s, "rn-1").ExpiresAt
	if held, err := RenewExecLease(ctx, s, "rn-1", task.ExecEpoch); err != nil || held {
		t.Fatalf("接管后旧执行体不得续租: held=%v err=%v", held, err)
	}
	if got := leaseOf(t, s, "rn-1").ExpiresAt; !got.Equal(expired) {
		t.Fatalf("失租调用不得改动 lease expires_at: %v → %v", expired, got)
	}

	// 同进程重领（epoch 前进）：旧 epoch 仍不得续，新 epoch 可续。
	fresh, ok, err := s.ClaimNextPending(ctx)
	if err != nil || !ok || fresh.ID != "rn-1" {
		t.Fatalf("reclaim: ok=%v err=%v", ok, err)
	}
	if held, err := RenewExecLease(ctx, s, "rn-1", task.ExecEpoch); err != nil || held {
		t.Fatalf("旧 epoch 不得续新租约: held=%v err=%v", held, err)
	}
	if held, err := RenewExecLease(ctx, s, "rn-1", fresh.ExecEpoch); err != nil || !held {
		t.Fatalf("新 epoch 应可自保续期: held=%v err=%v", held, err)
	}
}

// TestResetRunningDeadLetterReasonAfterHandoff 接管后多次重领仍失联的任务死信
// 原因如实指向接管后重领未完成；未接管任务保持原 OOM/超时文案。
func TestResetRunningDeadLetterReasonAfterHandoff(t *testing.T) {
	s := newLifecycleTestStore(t)
	s.RunnerID = "runner-a"
	ctx := context.Background()

	// 接管场景：领 → 接管回 pending → 同进程重领。
	ho := mustClaim(t, s, "dl-handoff")
	if _, err := s.TaskHandoff(ctx, ho.ID, "", "ops"); err != nil {
		t.Fatalf("TaskHandoff: %v", err)
	}
	if _, ok, err := s.ClaimNextPending(ctx); err != nil || !ok {
		t.Fatalf("reclaim after handoff: ok=%v err=%v", ok, err)
	}
	// 普通场景：直接领取。
	normal := pendingTask("dl-normal")
	normal.HeadSHA = "dl-normal"
	mustCreate(t, s, normal)
	if _, ok, err := s.ClaimNextPending(ctx); err != nil || !ok {
		t.Fatalf("claim normal: ok=%v err=%v", ok, err)
	}

	requeued, dead, err := s.ResetRunningToPendingWithLimit(ctx, 0, 1)
	if err != nil {
		t.Fatalf("ResetRunningToPendingWithLimit: %v", err)
	}
	if requeued != 0 || dead != 2 {
		t.Fatalf("requeued=%d dead=%d, want 0/2", requeued, dead)
	}
	gotH, err := s.GetTask(ctx, "dl-handoff")
	if err != nil {
		t.Fatal(err)
	}
	if gotH.Status != StatusFailed || gotH.FailReason != deadLetterHandoffFailReason {
		t.Fatalf("接管后死信原因不符: status=%s reason=%q", gotH.Status, gotH.FailReason)
	}
	gotN, err := s.GetTask(ctx, "dl-normal")
	if err != nil {
		t.Fatal(err)
	}
	if gotN.Status != StatusFailed || gotN.FailReason != deadLetterFailReason {
		t.Fatalf("普通死信原因不应改变: status=%s reason=%q", gotN.Status, gotN.FailReason)
	}
}
