package storage

// exec_lease_test.go —— V14-a 执行租约契约：领取授租、epoch 单调、同 Runner 重领
// 的僵尸围栏（ABA 关闭）、心跳续约、无 epoch 兼容。机制改动任一回归在此红。

import (
	"context"
	"testing"
	"time"
)

func pendingTask(id string) *Task {
	return &Task{
		ID: id, Kind: "code_review", Platform: "gitea", Owner: "o", Repo: "r",
		Number: "1", Status: StatusPending,
	}
}

func mustClaim(t *testing.T, s *Store, id string) *Task {
	t.Helper()
	mustCreate(t, s, pendingTask(id))
	task, ok, err := s.ClaimNextPending(context.Background())
	if err != nil || !ok {
		t.Fatalf("claim %s: ok=%v err=%v", id, ok, err)
	}
	if task.ID != id {
		t.Fatalf("claimed %s, want %s", task.ID, id)
	}
	return task
}

func leaseOf(t *testing.T, s *Store, taskID string) *ExecLease {
	t.Helper()
	var l ExecLease
	if err := s.db.Where("task_id = ?", taskID).First(&l).Error; err != nil {
		t.Fatalf("exec lease %s: %v", taskID, err)
	}
	return &l
}

// 领取即授租：epoch 从 1 起，holder 归属本实例，TTL 在未来。
func TestClaimGrantsExecLeaseAndEpoch(t *testing.T) {
	s := openTestStore(t)
	s.RunnerID = "runner-a"
	task := mustClaim(t, s, "el-1")
	if task.ExecEpoch != 1 {
		t.Fatalf("首领 epoch 应为 1: %d", task.ExecEpoch)
	}
	l := leaseOf(t, s, "el-1")
	if l.Holder != "runner-a" || l.Epoch != 1 {
		t.Fatalf("lease = %+v", l)
	}
	if !l.ExpiresAt.After(time.Now()) {
		t.Fatalf("TTL 应在未来: %v", l.ExpiresAt)
	}
}

// ABA 关闭（本包存在的核心理由）：stale 复位后**同一 Runner** 重领，epoch 前进；
// 僵尸执行体（持旧 epoch）的终态写入被围栏拒绝，新执行体写成功。
func TestReclaimBumpsEpochAndFencesZombie(t *testing.T) {
	s := openTestStore(t)
	s.RunnerID = "runner-a"
	ctx := context.Background()
	old := mustClaim(t, s, "el-aba")
	if old.ExecEpoch != 1 {
		t.Fatalf("epoch=%d", old.ExecEpoch)
	}
	initialLease := leaseOf(t, s, "el-aba")
	if initialLease.CreatedAt.IsZero() || initialLease.UpdatedAt.IsZero() {
		t.Fatalf("新租约时间应非零: created=%v updated=%v", initialLease.CreatedAt, initialLease.UpdatedAt)
	}
	// 心跳死亡 → 复位回 pending（不换 Runner，同实例再抢）。
	if err := s.db.Model(&Task{}).Where("id = ?", "el-aba").
		Update("heartbeat_at", time.Now().Add(-time.Hour)).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := s.ResetRunningToPending(ctx, time.Minute); err != nil {
		t.Fatal(err)
	}
	fresh, ok, err := s.ClaimNextPending(ctx)
	if err != nil || !ok {
		t.Fatalf("reclaim: ok=%v err=%v", ok, err)
	}
	if fresh.ExecEpoch != 2 {
		t.Fatalf("重领 epoch 应为 2: %d", fresh.ExecEpoch)
	}
	reclaimed := leaseOf(t, s, "el-aba")
	if !reclaimed.CreatedAt.Equal(initialLease.CreatedAt) {
		t.Fatalf("重领应保留 CreatedAt: before=%v after=%v", initialLease.CreatedAt, reclaimed.CreatedAt)
	}
	if reclaimed.CreatedAt.IsZero() || reclaimed.UpdatedAt.IsZero() {
		t.Fatalf("重领后时间应非零: created=%v updated=%v", reclaimed.CreatedAt, reclaimed.UpdatedAt)
	}
	if reclaimed.Epoch != 2 || reclaimed.Holder != "runner-a" {
		t.Fatalf("重领租约 = %+v", reclaimed)
	}
	// 僵尸终态（旧 epoch）→ fenced，不得覆盖。
	fenced, err := s.FinishTaskFencedWithOpts(ctx, "el-aba", StatusDone, "approve", "旧报告",
		"{}", "", 0, 0, FinishOptions{ExecEpoch: old.ExecEpoch})
	if err != nil {
		t.Fatal(err)
	}
	if !fenced {
		t.Fatal("僵尸终态应被 epoch 围栏拒绝")
	}
	if got, _ := s.GetTask(ctx, "el-aba"); got.Status != StatusRunning {
		t.Fatalf("僵尸写入不得改状态: %s", got.Status)
	}
	// 新执行体（当前 epoch）→ 写入成功。
	fenced, err = s.FinishTaskFencedWithOpts(ctx, "el-aba", StatusDone, "approve", "新报告",
		"{}", "", 0, 0, FinishOptions{ExecEpoch: fresh.ExecEpoch})
	if err != nil || fenced {
		t.Fatalf("新执行体写入应成功: fenced=%v err=%v", fenced, err)
	}
	if got, _ := s.GetTask(ctx, "el-aba"); got.Status != StatusDone || got.Report != "新报告" {
		t.Fatalf("终态 = %s / %q", got.Status, got.Report)
	}
}

// 心跳续约随租约保活：TouchHeartbeatsFor 续 exec_leases.expires_at。
func TestHeartbeatRenewsExecLease(t *testing.T) {
	s := openTestStore(t)
	s.RunnerID = "runner-a"
	ctx := context.Background()
	task := mustClaim(t, s, "el-hb")
	// 把租约拉到「临近过期但未过期」（续约窗口内），续约应把它推到 now+TTL。
	if err := s.db.Model(&ExecLease{}).Where("task_id = ?", "el-hb").
		Update("expires_at", time.Now().Add(10*time.Second)).Error; err != nil {
		t.Fatal(err)
	}
	before := leaseOf(t, s, "el-hb").ExpiresAt
	if err := s.TouchHeartbeatsFor(ctx, []string{"el-hb"}); err != nil {
		t.Fatal(err)
	}
	after := leaseOf(t, s, "el-hb").ExpiresAt
	if !after.After(before) {
		t.Fatalf("续约后应比续前更远: before=%v after=%v", before, after)
	}
	_ = task
}

// 无 epoch 兼容：legacy 终态路径（单测桩直接 finish）不被租约围栏误伤。
func TestFinishWithoutEpochCompat(t *testing.T) {
	s := openTestStore(t)
	s.RunnerID = "runner-a"
	ctx := context.Background()
	mustClaim(t, s, "el-compat")
	fenced, err := s.FinishTaskFencedWithOpts(ctx, "el-compat", StatusDone, "approve", "报告",
		"{}", "", 0, 0, FinishOptions{})
	if err != nil || fenced {
		t.Fatalf("无 epoch 兼容路径应成功: fenced=%v err=%v", fenced, err)
	}
}
