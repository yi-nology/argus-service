// runner_lease_lost_test.go —— V14-b 接管后的旧执行体退场（#346）：
// 围栏点检测失租（holder 清空/epoch 前进/租约过期）→ fireSteer + ErrExecLeaseLost；
// handleRunFailure 走优雅退场：主动接管场景终态写入被 epoch 围栏拒绝（零外部写，
// 不发公告/webhook），单纯租约过期时降级落 failed 等接管方重跑。
package runner

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/oekit/logx"
	"gorm.io/gorm"

	"github.com/yi-nology/argus/internal/sqlitex"
	"github.com/yi-nology/argus/internal/storage"
)

func testRunnerNopLog() logx.Logger { return logx.Nop() }

func claimedForHandoff(t *testing.T, st *storage.Store) *storage.Task {
	t.Helper()
	ctx := context.Background()
	st.RunnerID = "runner-a"
	task := storage.NewTask("code_review", "gitea", "o", "r", "1")
	if err := st.CreateTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	claimed, ok, err := st.ClaimNextPending(ctx)
	if err != nil || !ok {
		t.Fatalf("ClaimNextPending ok=%v err=%v", ok, err)
	}
	if claimed.ExecEpoch != 1 {
		t.Fatalf("首领 epoch = %d, want 1", claimed.ExecEpoch)
	}
	return claimed
}

// 主动接管后旧执行体在围栏点失租并触发协作中止（steer）。
func TestCheckCancelledExecLeaseLostAfterHandoff(t *testing.T) {
	r, st := newCancelTestRunner(t)
	ctx := context.Background()
	claimed := claimedForHandoff(t, st)

	var steered bool
	var steerCause error
	steerCtx := withSteerFire(ctx, func(cause error) { steered = true; steerCause = cause })
	if err := r.checkCancelled(steerCtx, claimed); err != nil {
		t.Fatalf("接管前 checkCancelled = %v, want nil", err)
	}
	if _, err := st.TaskHandoff(ctx, claimed.ID, "runner-b", "ops"); err != nil {
		t.Fatalf("TaskHandoff: %v", err)
	}
	if err := r.checkCancelled(steerCtx, claimed); !errors.Is(err, ErrExecLeaseLost) {
		t.Fatalf("接管后 checkCancelled = %v, want ErrExecLeaseLost", err)
	}
	if !steered {
		t.Fatal("失租应先发协作中止（fireSteer）")
	}
	// #375：失租取消 cause 必须是 ErrExecLeaseLost（不再统一落 kernel ErrSteered）。
	if !errors.Is(steerCause, ErrExecLeaseLost) {
		t.Fatalf("失租协作中止 cause = %v, want ErrExecLeaseLost", steerCause)
	}
}

// 主动接管的旧执行体退场：终态写入被 epoch 围栏拒绝 → 任务仍 pending、无终态字段
// （handleRunFailure 不走 finishTask → 不公告、不 webhook、不产生效果 Intent）。
func TestHandleRunFailureLeaseLostFencedZeroWrite(t *testing.T) {
	r, st := newCancelTestRunner(t)
	ctx := context.Background()
	claimed := claimedForHandoff(t, st)
	if _, err := st.TaskHandoff(ctx, claimed.ID, "runner-b", "ops"); err != nil {
		t.Fatalf("TaskHandoff: %v", err)
	}
	r.handleRunFailure(ctx, claimed, nil, fmt.Errorf("执行中断: %w", ErrExecLeaseLost))

	got, err := st.GetTask(ctx, claimed.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != storage.StatusPending {
		t.Fatalf("status = %q, want pending（旧执行体不得覆盖接管后的任务态）", got.Status)
	}
	if got.FinishedAt != nil || got.FailReason != "" {
		t.Fatalf("旧执行体写了终态字段: finished_at=%v fail_reason=%q", got.FinishedAt, got.FailReason)
	}
	if got.ExecEpoch != 2 {
		t.Fatalf("exec_epoch = %d, want 2（接管后的 epoch 不得回退）", got.ExecEpoch)
	}

	// 接管方（runner-b，新 epoch）可领取并正常收尾。
	st.RunnerID = "runner-b"
	fresh, ok, err := st.ClaimNextPending(ctx)
	if err != nil || !ok || fresh.ID != claimed.ID {
		t.Fatalf("接管方领取: ok=%v err=%v", ok, err)
	}
	r2 := &Runner{Store: st, Log: r.Log}
	if err := r2.checkCancelled(ctx, fresh); err != nil {
		t.Fatalf("接管方 checkCancelled = %v, want nil", err)
	}
}

// expireExecLeaseRow 把租约到期时间拨到过去（直连同一 SQLite 文件：
// 跨 TTL 等待不现实，过期是 TTL 语义的唯一可控注入点；测试导入不进生产依赖面）。
func expireExecLeaseRow(t *testing.T, dbPath, taskID string) {
	t.Helper()
	db, err := gorm.Open(sqlitex.Open(dbPath), &gorm.Config{})
	if err != nil {
		t.Fatalf("raw sqlite open: %v", err)
	}
	if err := db.Exec("UPDATE exec_leases SET expires_at = ? WHERE task_id = ?",
		time.Now().Add(-time.Second), taskID).Error; err != nil {
		t.Fatalf("过期租约注入失败: %v", err)
	}
	sqlDB, _ := db.DB()
	if sqlDB != nil {
		_ = sqlDB.Close()
	}
}

// 未被接管但租约过期（TTL 失联）：退场降级落 failed（任务仍归本执行体，围栏放行），
// 由后续重试/被动接管兜底重跑——不是硬杀进程也不是静默成功。
func TestHandleRunFailureLeaseLostExpiredDegradesToFailed(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "lease-expired.db")
	st, err := storage.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	r := &Runner{Store: st, Log: testRunnerNopLog()}
	ctx := context.Background()
	claimed := claimedForHandoff(t, st)
	// 只让租约过期，不做接管（任务仍 running 且 runner_id/epoch 匹配）。
	expireExecLeaseRow(t, dbPath, claimed.ID)
	if err := r.checkCancelled(ctx, claimed); !errors.Is(err, ErrExecLeaseLost) {
		t.Fatalf("过期租约 checkCancelled = %v, want ErrExecLeaseLost", err)
	}
	r.handleRunFailure(ctx, claimed, nil, fmt.Errorf("执行中断: %w", ErrExecLeaseLost))

	got, err := st.GetTask(ctx, claimed.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != storage.StatusFailed || got.FailReason != execLeaseLostReason {
		t.Fatalf("过期退场应降级 failed: status=%q reason=%q", got.Status, got.FailReason)
	}
	if got.FinishedAt == nil {
		t.Fatal("降级 failed 应写 finished_at")
	}
}
