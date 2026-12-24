// tenant_scan_isolation_test.go —— #294 回归：预算账本与控制面清单必须经
// GORM Query 回调注入租户/软删谓词（Scan 走 Row 回调会绕过，造成跨租户串账与泄露）。

package storage

import (
	"context"
	"testing"
	"time"

	"github.com/yi-nology/argus/internal/tenant"
)

func TestTenantBudgetLedgerScanScoped(t *testing.T) {
	s := openTenantTestStore(t)
	ctxA := tenant.NewContext(context.Background(), "tenant-a")
	ctxB := tenant.NewContext(context.Background(), "tenant-b")
	now := time.Now()

	mkTask := func(ctx context.Context, id string, tokens int, deleted bool) {
		t.Helper()
		task := &Task{
			ID: id, Kind: "code_review", Platform: "gitea", Owner: "acme", Repo: "ledger",
			Number: "1", Status: StatusDone, TokensUsed: tokens, CreatedAt: now,
		}
		if deleted {
			task.DeletedAt = &now
		}
		if err := s.db.WithContext(ctx).Create(task).Error; err != nil {
			t.Fatalf("create task %s: %v", id, err)
		}
	}
	mkTask(ctxA, "t-budget-a", 100, false)
	mkTask(ctxB, "t-budget-b", 200, false)
	mkTask(ctxA, "t-budget-deleted", 999, true)

	if err := s.RecordUsageEvent(ctxA, &UsageEvent{
		TaskID: "ue-a", InvocationID: "inv-a", Platform: "gitea", Owner: "acme", Repo: "ledger",
		InputTokens: 30, Status: UsageSettled, OccurredAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordUsageEvent(ctxB, &UsageEvent{
		TaskID: "ue-b", InvocationID: "inv-b", Platform: "gitea", Owner: "acme", Repo: "ledger",
		InputTokens: 40, Status: UsageSettled, OccurredAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	mkResv := func(ctx context.Context, taskID string, tokens int) {
		t.Helper()
		if err := s.db.WithContext(ctx).Create(&BudgetReservation{
			TaskID: taskID, Platform: "gitea", Owner: "acme", Repo: "ledger",
			Tokens: tokens, Status: ReservationReserved,
			ExpiresAt: now.Add(time.Hour), CreatedAt: now, UpdatedAt: now,
		}).Error; err != nil {
			t.Fatalf("create reservation %s: %v", taskID, err)
		}
	}
	mkResv(ctxA, "resv-a", 10)
	mkResv(ctxB, "resv-b", 20)

	since := now.Add(-time.Hour)
	checkScalar := func(name string, got, want int64, err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got != want {
			t.Fatalf("%s = %d, want %d", name, got, want)
		}
	}

	got, err := s.RepoMonthlyTokens(ctxA, "gitea", "acme", "ledger", since)
	checkScalar("RepoMonthlyTokens(tenant-a)", got, 100, err)
	got, err = s.RepoMonthlyTokens(ctxB, "gitea", "acme", "ledger", since)
	checkScalar("RepoMonthlyTokens(tenant-b)", got, 200, err)
	got, err = s.RepoMonthlyTokens(context.Background(), "gitea", "acme", "ledger", since)
	checkScalar("RepoMonthlyTokens(default)", got, 0, err)

	got, err = s.RepoMonthlyTokensReal(ctxA, "gitea", "acme", "ledger", since)
	checkScalar("RepoMonthlyTokensReal(tenant-a)", got, 30, err)
	got, err = s.RepoMonthlyTokensReal(ctxB, "gitea", "acme", "ledger", since)
	checkScalar("RepoMonthlyTokensReal(tenant-b)", got, 40, err)

	got, err = s.RepoMonthlyReserved(ctxA, "gitea", "acme", "ledger")
	checkScalar("RepoMonthlyReserved(tenant-a)", got, 10, err)
	got, err = s.RepoMonthlyReserved(ctxB, "gitea", "acme", "ledger")
	checkScalar("RepoMonthlyReserved(tenant-b)", got, 20, err)

	held, err := s.activeHeldTokens(ctxA, "gitea", "acme", "ledger", now, "other-task")
	checkScalar("activeHeldTokens(tenant-a)", held, 10, err)
	held, err = s.activeHeldTokens(ctxB, "gitea", "acme", "ledger", now, "other-task")
	checkScalar("activeHeldTokens(tenant-b)", held, 20, err)

	settled, err := s.settledNonHeldTokens(ctxA, "gitea", "acme", "ledger", since, now, "other-task")
	checkScalar("settledNonHeldTokens(tenant-a)", settled, 30, err)
	settled, err = s.settledNonHeldTokens(ctxB, "gitea", "acme", "ledger", since, now, "other-task")
	checkScalar("settledNonHeldTokens(tenant-b)", settled, 40, err)

	// 预算门实景：tenant-a 的配额判定只应看到自己的 done=100 + held=10；旧实现
	// 串入 tenant-b 的 200/20 与软删行 999，QuotaUsed 爆表误拒。
	res, err := s.ReserveRepoBudget(ctxA, ReserveInput{
		TaskID: "task-a-new", Platform: "gitea", Owner: "acme", Repo: "ledger",
		TaskBudget: 40, QuotaBudget: 150, Since: since,
	})
	if err != nil {
		t.Fatalf("ReserveRepoBudget: %v", err)
	}
	if res.Verdict != ReserveOK || res.QuotaUsed != 110 || res.GrantedTokens != 40 {
		t.Fatalf("ReserveRepoBudget = %+v, want verdict=OK quotaUsed=110 granted=40", res)
	}
}

func TestTenantSideEffectAdminListScoped(t *testing.T) {
	s := openTenantTestStore(t)
	ctxA := tenant.NewContext(context.Background(), "tenant-a")
	ctxB := tenant.NewContext(context.Background(), "tenant-b")
	now := time.Now().UTC()
	old := now.Add(-2 * time.Hour)
	until := now.Add(time.Hour)

	holder := "holder-a"
	fence := int64(1)
	mkAction := func(ctx context.Context, key, resource string) {
		t.Helper()
		if err := s.db.WithContext(ctx).Create(&sideEffectRow{
			EffectKey: key, Resource: resource, Status: sideEffectStatusUncertain,
			PayloadHash: "h", Reason: "test", Holder: &holder, Fence: &fence, LeaseUntil: &until,
			CreatedAt: old, UpdatedAt: old,
		}).Error; err != nil {
			t.Fatalf("create action %s: %v", key, err)
		}
	}
	mkAction(ctxA, "k-a", "res-a")
	mkAction(ctxB, "k-b", "res-b")
	// 同一资源串下的跨租户动作行（side_effects 主键是 effect_key，允许）。
	mkAction(ctxB, "k-shared", "res-a")

	mkFence := func(ctx context.Context, resource, holder string) {
		t.Helper()
		if err := s.db.WithContext(ctx).Create(&sideEffectFenceRow{
			Resource: resource, Fence: 1, Holder: holder, LeaseUntil: &until, UpdatedAt: now,
		}).Error; err != nil {
			t.Fatalf("create fence %s: %v", resource, err)
		}
	}
	mkFence(ctxA, "res-a", "holder-a")
	mkFence(ctxB, "res-b", "holder-b")

	admin := s.SideEffectAdmin()
	rowsA, err := admin.ListUncertain(ctxA, now, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(rowsA) != 1 || rowsA[0].Key != "k-a" {
		t.Fatalf("ListUncertain(tenant-a) = %+v, want only k-a", rowsA)
	}
	rowsB, err := admin.ListUncertain(ctxB, now, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(rowsB) != 2 {
		t.Fatalf("ListUncertain(tenant-b) len = %d, want 2 (k-b,k-shared): %+v", len(rowsB), rowsB)
	}

	leasesA, err := admin.ListActiveLeases(ctxA, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(leasesA) != 1 || leasesA[0].Resource != "res-a" {
		t.Fatalf("ListActiveLeases(tenant-a) = %+v, want only res-a", leasesA)
	}
	leasesB, err := admin.ListActiveLeases(ctxB, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(leasesB) != 1 || leasesB[0].Resource != "res-b" {
		t.Fatalf("ListActiveLeases(tenant-b) = %+v, want only res-b", leasesB)
	}

	plan, err := admin.DryRunForceRelease(ctxA, "res-a")
	if err != nil {
		t.Fatalf("DryRunForceRelease: %v", err)
	}
	if len(plan.Actions) != 1 || plan.Actions[0].Key != "k-a" {
		t.Fatalf("DryRunForceRelease actions = %+v, want only k-a", plan.Actions)
	}
}
