// budget_reserve_cancel_test.go —— 取消/心跳路径的预算预留生命周期（2026-12-05 审计）。
//
// 从 budget_reserve_test.go 拆出（同包，超过 400 行阈值）：两条守卫都验证
// 「任务终结或不再归属本实例后，预留不得继续被续期/占用」。
package storage

import (
	"context"
	"testing"
	"time"
)

// TestRequestTaskCancelReleasesReservation 操作员终止任务必须同步释放预算预留——
// 否则预留要等租约 TTL + 清扫周期才归还，期间同仓其他任务可能被配额拒绝。
func TestRequestTaskCancelReleasesReservation(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	tk := mkTask("tc1", nil, "sha1")
	tk.Status = StatusRunning
	if err := s.CreateTask(ctx, tk); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReserveRepoBudget(ctx, reserveIn("tc1", 200, 1000, 1000)); err != nil {
		t.Fatal(err)
	}
	if got := getReservation(t, s, "tc1"); got == nil || got.Status != ReservationReserved {
		t.Fatalf("前置预留应为 reserved: %+v", got)
	}
	res, err := s.RequestTaskCancel(ctx, "tc1", "")
	if err != nil || !res.Cancelled {
		t.Fatalf("RequestTaskCancel = %+v err=%v", res, err)
	}
	if got := getReservation(t, s, "tc1"); got == nil || got.Status != ReservationReleased {
		t.Fatalf("取消后预留应 released: %+v", got)
	}
}

// TestTouchHeartbeatsSkipsNonOwnedReservations 心跳只给「仍在 running 且归属
// 本实例」的任务续预留——被取消/接管的僵尸 ID 不得把已终结任务的预留继续续期。
func TestTouchHeartbeatsSkipsNonOwnedReservations(t *testing.T) {
	s := openTestStore(t)
	s.RunnerID = "runner-1"
	ctx := context.Background()

	own := mkTask("own1", nil, "sha1")
	own.Status = StatusRunning
	own.RunnerID = "runner-1"
	other := mkTask("other1", nil, "sha2")
	other.Status = StatusRunning
	other.RunnerID = "runner-2" // 另一个实例的任务
	for _, tk := range []*Task{own, other} {
		if err := s.CreateTask(ctx, tk); err != nil {
			t.Fatal(err)
		}
		if _, err := s.ReserveRepoBudget(ctx, reserveIn(tk.ID, 200, 1000, 1000)); err != nil {
			t.Fatal(err)
		}
	}
	beforeOwn := getReservation(t, s, "own1").ExpiresAt
	beforeOther := getReservation(t, s, "other1").ExpiresAt

	time.Sleep(1100 * time.Millisecond)
	if err := s.TouchHeartbeatsFor(ctx, []string{"own1", "other1"}); err != nil {
		t.Fatal(err)
	}
	if after := getReservation(t, s, "own1").ExpiresAt; !after.After(beforeOwn) {
		t.Fatalf("本实例 running 任务应续租: before=%v after=%v", beforeOwn, after)
	}
	if after := getReservation(t, s, "other1").ExpiresAt; !after.Equal(beforeOther) {
		t.Fatalf("他实例任务不得续租: before=%v after=%v", beforeOther, after)
	}
}
