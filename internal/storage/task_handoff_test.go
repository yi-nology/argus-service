// task_handoff_test.go —— V14-b 主动接管协议（#346）存储面契约：
// epoch 易主、接管标记、旧执行体续约/围栏/终态全被拒（零外部写的落库基础）、
// 接管方重跑成功、不可接管状态的拒绝语义。
package storage

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"
)

func decodeArts(t *testing.T, task *Task) map[string]string {
	t.Helper()
	out := map[string]string{}
	if task.ArtifactsJSON == "" {
		return out
	}
	if err := json.Unmarshal([]byte(task.ArtifactsJSON), &out); err != nil {
		t.Fatalf("artifacts_json 解析失败: %v (%s)", err, task.ArtifactsJSON)
	}
	return out
}

// epoch 易主 + 接管标记 + 旧执行体退场（续约被拒 / 围栏点失租 / 终态写入 fenced）
// + 接管方重跑成功。
func TestTaskHandoffBumpsEpochAndFencesOldExecutor(t *testing.T) {
	s := openTestStore(t)
	s.RunnerID = "runner-a"
	ctx := context.Background()
	claimed := mustClaim(t, s, "ho-1")
	if claimed.ExecEpoch != 1 {
		t.Fatalf("首领 epoch = %d, want 1", claimed.ExecEpoch)
	}

	res, err := s.TaskHandoff(ctx, "ho-1", "runner-b", "节点故障")
	if err != nil {
		t.Fatalf("TaskHandoff: %v", err)
	}
	if res.TaskID != "ho-1" || res.Status != StatusPending || res.From != "runner-a" || res.To != "runner-b" || res.Epoch != 2 {
		t.Fatalf("handoff 回执 = %+v", res)
	}
	l := leaseOf(t, s, "ho-1")
	if l.Epoch != 2 || l.Holder != "" || l.HandoffFrom != "runner-a" || l.HandoffAt == nil {
		t.Fatalf("接管后租约 = %+v", l)
	}
	if l.ExpiresAt.After(time.Now().Add(time.Second)) {
		t.Fatalf("接管后租约应立即作废（不等 TTL）: expires_at=%v", l.ExpiresAt)
	}
	got, err := s.GetTask(ctx, "ho-1")
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != StatusPending || got.RunnerID != "" || got.ExecEpoch != 2 {
		t.Fatalf("接管后任务 = status=%s runner=%q epoch=%d", got.Status, got.RunnerID, got.ExecEpoch)
	}
	if got.HeartbeatAt != nil || got.FinishedAt != nil {
		t.Fatalf("接管后应清空 heartbeat/finished: hb=%v fin=%v", got.HeartbeatAt, got.FinishedAt)
	}
	arts := decodeArts(t, got)
	if arts[ArtifactHandoffFrom] != "runner-a" || arts[ArtifactHandoffTo] != "runner-b" ||
		arts[ArtifactHandoffEpoch] != "2" || arts[ArtifactHandoffAt] == "" ||
		arts[ArtifactHandoffReason] != "节点故障" {
		t.Fatalf("接管 artifacts 缺失/失真: %v", arts)
	}

	// 旧执行体围栏点：租约不再归它（holder 清空 + epoch 前进）。
	held, err := s.ExecLeaseHeld(ctx, "ho-1", "runner-a", 1)
	if err != nil || held {
		t.Fatalf("旧执行体不应再持租: held=%v err=%v", held, err)
	}
	// 旧执行体续约被拒（holder 条件失配 → 0 行续期，不帮僵尸续命）。
	if n, rerr := renewExecLeasesFor(s.db, "runner-a", []string{"ho-1"}, time.Now()); rerr != nil || n != 0 {
		t.Fatalf("旧执行体续约应被拒: n=%d err=%v", n, rerr)
	}
	// 旧执行体终态写入被 epoch 围栏拒绝（零外部写 / 不覆盖任务态）。
	fenced, err := s.FinishTaskFencedWithOpts(ctx, "ho-1", StatusFailed, "", "", "", "lost", 0, 0,
		FinishOptions{ExecEpoch: 1})
	if err != nil || !fenced {
		t.Fatalf("旧执行体终态应 fenced: fenced=%v err=%v", fenced, err)
	}
	got, _ = s.GetTask(ctx, "ho-1")
	if got.Status != StatusPending || got.FailReason != "" || got.FinishedAt != nil {
		t.Fatalf("旧执行体不得改任务态: status=%s fail_reason=%q", got.Status, got.FailReason)
	}

	// 接管方领取重跑：epoch 再 +1，接管标记被清空（只描述上一个持有者）。
	s.RunnerID = "runner-b"
	fresh, ok, err := s.ClaimNextPending(ctx)
	if err != nil || !ok || fresh.ID != "ho-1" {
		t.Fatalf("接管方领取: ok=%v err=%v task=%+v", ok, err, fresh)
	}
	if fresh.ExecEpoch != 3 {
		t.Fatalf("接管方 epoch = %d, want 3", fresh.ExecEpoch)
	}
	l2 := leaseOf(t, s, "ho-1")
	if l2.Holder != "runner-b" || l2.Epoch != 3 || l2.HandoffFrom != "" || l2.HandoffAt != nil {
		t.Fatalf("接管方租约 = %+v", l2)
	}
	if held, herr := s.ExecLeaseHeld(ctx, "ho-1", "runner-b", fresh.ExecEpoch); herr != nil || !held {
		t.Fatalf("接管方应持租: held=%v err=%v", held, herr)
	}
	fenced, err = s.FinishTaskFencedWithOpts(ctx, "ho-1", StatusDone, "approve", "重跑报告", "{}", "", 0, 0,
		FinishOptions{ExecEpoch: fresh.ExecEpoch})
	if err != nil || fenced {
		t.Fatalf("接管方终态应成功: fenced=%v err=%v", fenced, err)
	}
	if done, _ := s.GetTask(ctx, "ho-1"); done.Status != StatusDone || done.Report != "重跑报告" {
		t.Fatalf("接管方终态 = %s / %q", done.Status, done.Report)
	}
}

// 不可接管状态：任务不存在 / 非 running / running 无租约 / 已接管过。
func TestTaskHandoffRejectsNonHandoffable(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	if _, err := s.TaskHandoff(ctx, "no-such", "", ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("不存在任务 = %v, want ErrNotFound", err)
	}
	// 先占位 pending 队列再断言不可接管：claim 是 FIFO，须先领取唯一 pending 任务。
	s.RunnerID = "runner-a"
	mustClaim(t, s, "ho-once")
	if _, err := s.TaskHandoff(ctx, "ho-once", "", ""); err != nil {
		t.Fatalf("首次接管失败: %v", err)
	}
	if _, err := s.TaskHandoff(ctx, "ho-once", "", ""); !errors.Is(err, ErrTaskNotHandoffable) {
		t.Fatalf("已回队任务二次接管 = %v, want ErrTaskNotHandoffable", err)
	}
	p2 := pendingTask("ho-pending")
	p2.Number = "2"
	mustCreate(t, s, p2)
	if _, err := s.TaskHandoff(ctx, "ho-pending", "", ""); !errors.Is(err, ErrTaskNotHandoffable) {
		t.Fatalf("pending 任务 = %v, want ErrTaskNotHandoffable", err)
	}
	stub := pendingTask("ho-nolease")
	stub.Number = "3"
	stub.Status = StatusRunning
	mustCreate(t, s, stub)
	if _, err := s.TaskHandoff(ctx, "ho-nolease", "", ""); !errors.Is(err, ErrTaskNotHandoffable) {
		t.Fatalf("running 无租约任务 = %v, want ErrTaskNotHandoffable", err)
	}
}

// 租约在未接管时单纯过期：ExecLeaseHeld 为 false（围栏点失租），持租判据
// 绑定 TTL——避免「僵尸一直续命」。
func TestExecLeaseHeldExpiredIsLost(t *testing.T) {
	s := openTestStore(t)
	s.RunnerID = "runner-a"
	ctx := context.Background()
	mustClaim(t, s, "ho-exp")
	if held, err := s.ExecLeaseHeld(ctx, "ho-exp", "runner-a", 1); err != nil || !held {
		t.Fatalf("续期窗口内应持租: held=%v err=%v", held, err)
	}
	if err := s.db.Model(&ExecLease{}).Where("task_id = ?", "ho-exp").
		Update("expires_at", time.Now().Add(-time.Second)).Error; err != nil {
		t.Fatal(err)
	}
	if held, err := s.ExecLeaseHeld(ctx, "ho-exp", "runner-a", 1); err != nil || held {
		t.Fatalf("过期租约应失租: held=%v err=%v", held, err)
	}
	if held, err := s.ExecLeaseHeld(ctx, "ho-exp", "runner-b", 1); err != nil || held {
		t.Fatalf("他实例不应持租: held=%v err=%v", held, err)
	}
	if held, err := s.ExecLeaseHeld(ctx, "ho-exp", "runner-a", 2); err != nil || held {
		t.Fatalf("epoch 失配不应持租: held=%v err=%v", held, err)
	}
}
