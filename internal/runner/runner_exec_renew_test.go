// runner_exec_renew_test.go —— #366 回归：运行中被主动接管后同副本立即重领的
// 修复闭环（执行体自保续期 + 同进程认领避让 + 失租统一收口 + 只公告一次）。
package runner

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	oagentprogress "github.com/oagentkit/runtime/progress"
	"github.com/oekit/logx"
	"gorm.io/gorm"

	"github.com/yi-nology/argus/internal/gakloop"
	"github.com/yi-nology/argus/internal/progress"
	"github.com/yi-nology/argus/internal/sqlitex"
	"github.com/yi-nology/argus/internal/storage"
)

// readExecLeaseExpiry 直读 exec_leases.expires_at（验证续租推进；与
// expireExecLeaseRow 同款测试侧注入/观测，不进生产依赖面）。
func readExecLeaseExpiry(t *testing.T, dbPath, taskID string) time.Time {
	t.Helper()
	db, err := gorm.Open(sqlitex.Open(dbPath), &gorm.Config{})
	if err != nil {
		t.Fatalf("raw sqlite open: %v", err)
	}
	defer func() {
		sqlDB, _ := db.DB()
		if sqlDB != nil {
			_ = sqlDB.Close()
		}
	}()
	var lease storage.ExecLease
	if err := db.Where("task_id = ?", taskID).First(&lease).Error; err != nil {
		t.Fatalf("读取 exec lease %s: %v", taskID, err)
	}
	return lease.ExpiresAt
}

// TestTakeoverReclaimRenewalAndSingleAnnounce 模拟「旧执行体阻塞在 LLM 调用 +
// 主动接管 + 同进程重领 + 旧执行体先退出」：
//  1. 旧执行体存活期间，本进程认领对该任务避让（ok=false），不产生进程内重叠；
//  2. 旧执行体失租后自保续期立即停止（不续死租/不续新租约）；
//  3. 旧执行体在 steer 取消后经 exec_lease_lost 收口（fenced 零写入、不公告）；
//  4. 旧执行体退场后同进程可重领，新执行体自保续期持续不断（旧执行体退出不影响）；
//  5. 新执行体最终 done，终态公告只落一次。
func TestTakeoverReclaimRenewalAndSingleAnnounce(t *testing.T) {
	oldInterval := execLeaseRenewInterval
	execLeaseRenewInterval = 10 * time.Millisecond
	t.Cleanup(func() { execLeaseRenewInterval = oldInterval })

	dbPath := filepath.Join(t.TempDir(), "takeover-366.db")
	st, err := storage.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	st.RunnerID = "runner-a"
	ctx := context.Background()
	r := &Runner{Store: st, Bus: oagentprogress.NewBus[progress.Event](), Log: logx.Nop()}

	task := storage.NewTask("code_review", "gitea", "o", "r", "366")
	if err := st.CreateTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	oldTask, ok, err := st.ClaimNextPending(ctx)
	if err != nil || !ok || oldTask.ExecEpoch != 1 {
		t.Fatalf("旧执行体领取: ok=%v err=%v epoch=%d", ok, err, oldTask.ExecEpoch)
	}

	// 旧执行体开始执行（登记活跃 + 自保续期），正阻塞在 LLM 调用里。
	storage.BeginTaskExecution(st, oldTask.ID)
	oldCtx, fireOldSteer := gakloop.Signal(context.Background())
	stopOld := startExecLeaseRenewer(r, oldCtx, oldTask)

	// 主动接管：任务回 pending、epoch=2、旧租约立即作废。
	if _, err := st.TaskHandoff(ctx, oldTask.ID, "", "ops"); err != nil {
		t.Fatalf("TaskHandoff: %v", err)
	}
	handoffLeaseExpiry := readExecLeaseExpiry(t, dbPath, oldTask.ID)
	time.Sleep(50 * time.Millisecond) // 让旧执行体续期循环多次碰到失租
	if got := readExecLeaseExpiry(t, dbPath, oldTask.ID); !got.Equal(handoffLeaseExpiry) {
		t.Fatalf("接管后旧执行体自保续期仍在续死租: %v → %v", handoffLeaseExpiry, got)
	}

	// 同进程重领避让：旧执行体尚未退场，本进程不得重领该任务。
	if _, ok, err := st.ClaimNextPending(ctx); err != nil || ok {
		t.Fatalf("旧执行体未退场时同进程不得重领: ok=%v err=%v", ok, err)
	}

	// 旧执行体在 LLM 调用里被 steer 取消后退场：走 exec_lease_lost 收口（fenced 零写）。
	fireOldSteer()
	r.handleRunFailure(oldCtx, oldTask, nil, fmt.Errorf("llm call: %w", context.Canceled))
	stopOld()
	storage.EndTaskExecution(st, oldTask.ID)

	afterOld, err := st.GetTask(ctx, oldTask.ID)
	if err != nil {
		t.Fatal(err)
	}
	if afterOld.Status != storage.StatusPending || afterOld.ExecEpoch != 2 ||
		afterOld.FailReason != "" || afterOld.FinishedAt != nil {
		t.Fatalf("旧执行体退场不得写任务态: status=%s epoch=%d reason=%q", afterOld.Status, afterOld.ExecEpoch, afterOld.FailReason)
	}
	if n := len(finishedOutbox(t, st)); n != 0 {
		t.Fatalf("旧执行体被接管场景不得公告: %d", n)
	}

	// 旧执行体退场后同进程可重领（epoch 3）。
	fresh, ok, err := st.ClaimNextPending(ctx)
	if err != nil || !ok || fresh.ID != oldTask.ID || fresh.ExecEpoch != 3 {
		t.Fatalf("旧执行体退场后重领: ok=%v err=%v task=%+v", ok, err, fresh)
	}

	// 新执行体自保续期：旧执行体已退出，仍须持续续租（不依赖池的在途集合）。
	storage.BeginTaskExecution(st, fresh.ID)
	freshCtx, cancelFresh := gakloop.Signal(context.Background())
	stopNew := startExecLeaseRenewer(r, freshCtx, fresh)
	expiry1 := readExecLeaseExpiry(t, dbPath, fresh.ID)
	waitLeaseAdvanced := func(prev time.Time, why string) time.Time {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			if cur := readExecLeaseExpiry(t, dbPath, fresh.ID); cur.After(prev) {
				return cur
			}
			time.Sleep(5 * time.Millisecond)
		}
		t.Fatalf("新执行体续租中断（%s）", why)
		return prev
	}
	expiry2 := waitLeaseAdvanced(expiry1, "旧执行体退出后首个续期周期")
	_ = waitLeaseAdvanced(expiry2, "连续续期")

	// 新执行体正常收尾 done：公告只落一次。
	fenced, ferr := finishTask(r, ctx, terminalWrite{
		Task: fresh, Cause: causeDone, Verdict: "approve", Report: "ok",
		ResultJSON: "{}", Tokens: 1, Announce: true,
	})
	if ferr != nil || fenced {
		t.Fatalf("新执行体终态: fenced=%v err=%v", fenced, ferr)
	}
	stopNew()
	cancelFresh()
	storage.EndTaskExecution(st, fresh.ID)

	done, err := st.GetTask(ctx, fresh.ID)
	if err != nil {
		t.Fatal(err)
	}
	if done.Status != storage.StatusDone || done.ExecEpoch != 3 || done.Verdict != "approve" {
		t.Fatalf("任务终态不符: status=%s epoch=%d verdict=%s", done.Status, done.ExecEpoch, done.Verdict)
	}
	finished := finishedOutbox(t, st)
	if len(finished) != 1 {
		t.Fatalf("done 应只公告一次: %d", len(finished))
	}
	if finished[0].Status != storage.StatusDone {
		t.Fatalf("公告事件不符: %+v", finished[0])
	}
}

// TestHandleRunFailureLeaseLostSteerCancelNotRequeued 运行中被接管后 ctx 被 steer
// 取消（下游错误未带 ErrExecLeaseLost）时，失租兜底判据先于 ctx.Err 回队分支：
// 走 exec_lease_lost 收口落 failed（租约过期形态），不再误走回队/保持 running。
func TestHandleRunFailureLeaseLostSteerCancelNotRequeued(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "steer-lost.db")
	st, err := storage.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	r := &Runner{Store: st, Log: logx.Nop()}
	claimed := claimedForHandoff(t, st) // runner-a / epoch 1
	expireExecLeaseRow(t, dbPath, claimed.ID)

	steerCtx, fire := gakloop.Signal(context.Background())
	fire()
	r.handleRunFailure(steerCtx, claimed, nil, fmt.Errorf("llm call: %w", context.Canceled))

	got, err := st.GetTask(context.Background(), claimed.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != storage.StatusFailed || got.FailReason != execLeaseLostReason {
		t.Fatalf("失租应走 exec_lease_lost 收口 failed，而非回队: status=%s reason=%q", got.Status, got.FailReason)
	}
}

// TestExecLeaseRenewerStopsQuietlyAfterTerminal 终态写入释放租约后续期器不得
// 误触发失租取消：否则成功审查的收尾旁路（marker/check/sink）会被静默跳过。
func TestExecLeaseRenewerStopsQuietlyAfterTerminal(t *testing.T) {
	oldInterval := execLeaseRenewInterval
	execLeaseRenewInterval = 5 * time.Millisecond
	t.Cleanup(func() { execLeaseRenewInterval = oldInterval })

	dbPath := filepath.Join(t.TempDir(), "renew-terminal.db")
	st, err := storage.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	st.RunnerID = "runner-a"
	r := &Runner{Store: st, Log: logx.Nop()}
	task := storage.NewTask("code_review", "gitea", "o", "r", "term-1")
	if err := st.CreateTask(context.Background(), task); err != nil {
		t.Fatal(err)
	}
	claimed, ok, err := st.ClaimNextPending(context.Background())
	if err != nil || !ok || claimed == nil {
		t.Fatalf("claim: ok=%v err=%v", ok, err)
	}
	ctx, fire := gakloop.Signal(context.Background())
	stop := startExecLeaseRenewer(r, ctx, claimed)
	fenced, ferr := finishTask(r, context.Background(), terminalWrite{
		Task: claimed, Cause: causeDone, Verdict: "approve", Report: "ok",
		ResultJSON: "{}", Tokens: 1,
	})
	if ferr != nil || fenced {
		t.Fatalf("finishTask: fenced=%v err=%v", fenced, ferr)
	}
	time.Sleep(60 * time.Millisecond) // 多个续期周期（租约已释放、任务已终态）
	if ctx.Err() != nil {
		t.Fatalf("终态释放租约后续期器不得取消 ctx（cause=%v）", context.Cause(ctx))
	}
	stop()
	fire()
}
