// side_effects_epoch_test.go —— V14-c epoch × Intent（#347）存储契约：
// Acquire 写入执行 epoch；Renew（Confirm）/Complete（Commit）在 epoch 易主或
// 执行租约过期时拒绝（ErrFenceStale，不降级）；无围栏/存量 epoch=0 兼容；
// Abandon/MarkUncertain/ResolveUncertain 清理与对账路径不受影响。
package storage

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/yi-nology/goagent-kernel/sideeffect"
)

func epochTestAction(key, resource string) sideeffect.Action {
	return sideeffect.Action{Key: sideeffect.Key(key), Resource: resource,
		Payload: []byte("p"), RetrySafety: sideeffect.RetrySafetyUnsafe}
}

func sideEffectRowOf(t *testing.T, s *Store, key string) sideEffectRow {
	t.Helper()
	var row sideEffectRow
	if err := s.db.Where("effect_key = ?", key).Take(&row).Error; err != nil {
		t.Fatalf("读 side_effects %s: %v", key, err)
	}
	return row
}

func fenceCtx(taskID string, epoch int64) context.Context {
	return WithExecFence(context.Background(), ExecFence{TaskID: taskID, Epoch: epoch})
}

// 正常路径：Acquire 写入当前 epoch → Renew/Complete 放行 → Complete 清 epoch。
func TestSideEffectEpochBoundAndCleared(t *testing.T) {
	s := openTestStore(t)
	s.RunnerID = "runner-a"
	task := mustClaim(t, s, "ep-1")
	st := s.SideEffects()
	ctx := fenceCtx(task.ID, task.ExecEpoch)
	act := epochTestAction("k-ok", "res-ok")

	outcome, lease, _, err := st.Acquire(ctx, act, time.Minute)
	if err != nil || outcome != sideeffect.OutcomeApplied {
		t.Fatalf("Acquire: outcome=%v err=%v", outcome, err)
	}
	if row := sideEffectRowOf(t, s, "k-ok"); row.Epoch != 1 {
		t.Fatalf("Acquire 应写入执行 epoch=1: %d", row.Epoch)
	}
	if _, err := st.Renew(ctx, act, lease, time.Minute); err != nil {
		t.Fatalf("Renew（Confirm）应放行: %v", err)
	}
	if _, err := st.Complete(ctx, act, lease, sideeffect.Result{Payload: []byte("ok")}); err != nil {
		t.Fatalf("Complete（Commit）应放行: %v", err)
	}
	row := sideEffectRowOf(t, s, "k-ok")
	if row.Status != sideEffectStatusDone || row.Epoch != 0 || row.Fence != nil {
		t.Fatalf("Complete 后行 = status=%s epoch=%d fence=%v", row.Status, row.Epoch, row.Fence)
	}
}

// epoch 易主（主动接管）：僵尸 Renew/Complete 被拒（ErrFenceStale），apply 未发生；
// Abandon 清理路径可撤销旧意图；接管方新 epoch 正常 Acquire/Renew/Complete。
func TestSideEffectEpochSupersededRejectsZombie(t *testing.T) {
	s := openTestStore(t)
	s.RunnerID = "runner-a"
	task := mustClaim(t, s, "ep-2")
	st := s.SideEffects()
	ctx := fenceCtx(task.ID, task.ExecEpoch)
	act := epochTestAction("k-super", "res-super")
	outcome, lease, _, err := st.Acquire(ctx, act, time.Minute)
	if err != nil || outcome != sideeffect.OutcomeApplied {
		t.Fatalf("Acquire: outcome=%v err=%v", outcome, err)
	}
	if _, err := s.TaskHandoff(context.Background(), task.ID, "runner-b", "ops"); err != nil {
		t.Fatalf("TaskHandoff: %v", err)
	}
	// 旧执行体（epoch1）Confirm 被拒。
	if _, err := st.Renew(ctx, act, lease, time.Minute); !errors.Is(err, sideeffect.ErrFenceStale) {
		t.Fatalf("易主后 Renew = %v, want ErrFenceStale", err)
	}
	// Commit 同样被拒，且不改写既有意图状态。
	if _, err := st.Complete(ctx, act, lease, sideeffect.Result{Payload: []byte("zombie")}); !errors.Is(err, sideeffect.ErrFenceStale) {
		t.Fatalf("易主后 Complete = %v, want ErrFenceStale", err)
	}
	row := sideEffectRowOf(t, s, "k-super")
	if row.Status != sideEffectStatusPending || row.Fence == nil || row.Epoch != 1 {
		t.Fatalf("被拒的 Complete 不得改行: status=%s fence=%v epoch=%d", row.Status, row.Fence, row.Epoch)
	}
	// 伪造新 epoch 的 ctx 但 DB 执行租约 holder 已清空（接管未领取）→ 仍拒。
	if _, err := st.Renew(fenceCtx(task.ID, 2), act, lease, time.Minute); !errors.Is(err, sideeffect.ErrFenceStale) {
		t.Fatalf("伪造 epoch ctx Renew = %v, want ErrFenceStale", err)
	}
	// 清理路径 Abandon 不受 epoch 强校验（kernel 资格检查失败后撤销意图，避免 Key 卡死）。
	if err := st.Abandon(ctx, act, lease, "资格已失效"); err != nil {
		t.Fatalf("Abandon 清理路径应成功: %v", err)
	}
	if row := sideEffectRowOf(t, s, "k-super"); row.Fence != nil || row.Epoch != 0 {
		t.Fatalf("Abandon 应撤销意图并清 epoch: fence=%v epoch=%d", row.Fence, row.Epoch)
	}
	// 接管方领取（epoch3）后同 Key 正常执行。
	s.RunnerID = "runner-b"
	fresh, ok, err := s.ClaimNextPending(context.Background())
	if err != nil || !ok || fresh.ExecEpoch != 3 {
		t.Fatalf("接管方领取: ok=%v err=%v epoch=%d", ok, err, fresh.ExecEpoch)
	}
	newCtx := fenceCtx(fresh.ID, fresh.ExecEpoch)
	outcome, lease2, _, err := st.Acquire(newCtx, act, time.Minute)
	if err != nil || outcome != sideeffect.OutcomeApplied {
		t.Fatalf("接管方 Acquire: outcome=%v err=%v", outcome, err)
	}
	if row := sideEffectRowOf(t, s, "k-super"); row.Epoch != 3 {
		t.Fatalf("接管方意图 epoch=3: %d", row.Epoch)
	}
	if _, err := st.Renew(newCtx, act, lease2, time.Minute); err != nil {
		t.Fatalf("接管方 Renew: %v", err)
	}
	if _, err := st.Complete(newCtx, act, lease2, sideeffect.Result{Payload: []byte("ok")}); err != nil {
		t.Fatalf("接管方 Complete: %v", err)
	}
}

// 执行租约过期（未接管）：epoch 未变但租约失效 → Renew/Complete 被拒。
func TestSideEffectEpochExpiredLeaseRejected(t *testing.T) {
	s := openTestStore(t)
	s.RunnerID = "runner-a"
	task := mustClaim(t, s, "ep-3")
	st := s.SideEffects()
	ctx := fenceCtx(task.ID, task.ExecEpoch)
	act := epochTestAction("k-exp", "res-exp")
	_, lease, _, err := st.Acquire(ctx, act, time.Minute)
	if err != nil {
		t.Fatalf("Acquire: %v", err)
	}
	if err := s.db.Model(&ExecLease{}).Where("task_id = ?", task.ID).
		Update("expires_at", time.Now().Add(-time.Second)).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := st.Renew(ctx, act, lease, time.Minute); !errors.Is(err, sideeffect.ErrFenceStale) {
		t.Fatalf("租约过期 Renew = %v, want ErrFenceStale", err)
	}
	if _, err := st.Complete(ctx, act, lease, sideeffect.Result{}); !errors.Is(err, sideeffect.ErrFenceStale) {
		t.Fatalf("租约过期 Complete = %v, want ErrFenceStale", err)
	}
}

// 无执行围栏（存量路径/非任务面）：epoch=0，易主不影响（兼容语义不回退）。
func TestSideEffectEpochLegacyNoFenceUnaffected(t *testing.T) {
	s := openTestStore(t)
	s.RunnerID = "runner-a"
	task := mustClaim(t, s, "ep-4")
	st := s.SideEffects()
	plain := context.Background()
	act := epochTestAction("k-legacy", "res-legacy")
	outcome, lease, _, err := st.Acquire(plain, act, time.Minute)
	if err != nil || outcome != sideeffect.OutcomeApplied {
		t.Fatalf("Acquire: outcome=%v err=%v", outcome, err)
	}
	if row := sideEffectRowOf(t, s, "k-legacy"); row.Epoch != 0 {
		t.Fatalf("无围栏意图 epoch 应为 0: %d", row.Epoch)
	}
	if _, err := s.TaskHandoff(plain, task.ID, "runner-b", "ops"); err != nil {
		t.Fatalf("TaskHandoff: %v", err)
	}
	if _, err := st.Renew(plain, act, lease, time.Minute); err != nil {
		t.Fatalf("存量 epoch=0 不应被 epoch 校验拒: %v", err)
	}
	if _, err := st.Complete(plain, act, lease, sideeffect.Result{Payload: []byte("legacy")}); err != nil {
		t.Fatalf("存量 Complete 不应被拒: %v", err)
	}
}

// 对账路径不受 epoch 校验影响：MarkUncertain 清理不强校验、ResolveUncertain 正常裁决。
func TestSideEffectEpochReconcileUnaffected(t *testing.T) {
	s := openTestStore(t)
	s.RunnerID = "runner-a"
	task := mustClaim(t, s, "ep-5")
	st := s.SideEffects()
	ctx := fenceCtx(task.ID, task.ExecEpoch)
	act := epochTestAction("k-rec", "res-rec")
	_, lease, _, err := st.Acquire(ctx, act, time.Minute)
	if err != nil {
		t.Fatalf("Acquire: %v", err)
	}
	if _, err := s.TaskHandoff(context.Background(), task.ID, "runner-b", "ops"); err != nil {
		t.Fatalf("TaskHandoff: %v", err)
	}
	// 结果未知标记（施加失败收尾路径）不因 epoch 易主而卡死。
	if err := st.MarkUncertain(ctx, act, lease, "施加后记账失败"); err != nil {
		t.Fatalf("MarkUncertain 应成功: %v", err)
	}
	if row := sideEffectRowOf(t, s, "k-rec"); row.Status != sideEffectStatusUncertain || row.Epoch != 0 {
		t.Fatalf("MarkUncertain 后行 = status=%s epoch=%d", row.Status, row.Epoch)
	}
	_ = st.Release(ctx, act, lease)
	outcome, res, err := st.ResolveUncertain(context.Background(), act,
		sideeffect.Resolution{Applied: true, Result: sideeffect.Result{Payload: []byte("reconciled")}})
	if err != nil || outcome != sideeffect.OutcomeReplayed || string(res.Payload) != "reconciled" {
		t.Fatalf("ResolveUncertain: outcome=%v res=%q err=%v", outcome, res.Payload, err)
	}
	if row := sideEffectRowOf(t, s, "k-rec"); row.Status != sideEffectStatusDone || row.Epoch != 0 {
		t.Fatalf("裁决后行 = status=%s epoch=%d", row.Status, row.Epoch)
	}
}
