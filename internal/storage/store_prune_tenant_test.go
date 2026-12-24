// store_prune_tenant_test.go —— #298 回归：保留期清理/启动对账后台路径必须
// tenant.WithoutScope 覆盖非 default 租户；PruneStalePrints 必须按主键清理，
// 不能按内容指纹跨 PR/跨租户误删。

package storage

import (
	"context"
	"testing"
	"time"

	"github.com/yi-nology/argus/internal/tenant"
)

func TestPruneBackgroundPathsCoverNonDefaultTenant(t *testing.T) {
	s := openTenantTestStore(t)
	ctxA := tenant.NewContext(context.Background(), "tenant-a")
	ctxB := tenant.NewContext(context.Background(), "tenant-b")
	now := time.Now()
	old := now.Add(-72 * time.Hour)
	cutoff := now.Add(-time.Hour)

	countCtx := func(ctx context.Context, model any, where string, args ...any) int64 {
		t.Helper()
		var n int64
		q := s.db.WithContext(ctx).Model(model)
		if where != "" {
			q = q.Where(where, args...)
		}
		if err := q.Count(&n).Error; err != nil {
			t.Fatalf("count: %v", err)
		}
		return n
	}

	// QA 会话：tenant-a 超龄 + tenant-b 同 session_key 新鲜（不得误删）。
	const shareKey = "gitea:acme/app#1"
	if err := s.db.WithContext(ctxA).Create(&QASession{SessionKey: shareKey, HistoryJSON: "a", UpdatedAt: old}).Error; err != nil {
		t.Fatal(err)
	}
	if err := s.db.WithContext(ctxB).Create(&QASession{SessionKey: shareKey, HistoryJSON: "b", UpdatedAt: now}).Error; err != nil {
		t.Fatal(err)
	}

	// 指纹 + 别名。
	if err := s.db.WithContext(ctxA).Create(&FindingPrint{
		Platform: "gitea", Owner: "acme", Repo: "app", Number: "1", Print: "fp-prune-old",
		Status: "open", FirstSeenAt: old, LastSeenAt: old,
	}).Error; err != nil {
		t.Fatal(err)
	}
	if err := s.db.WithContext(ctxA).Create(&PrintAlias{
		Platform: "gitea", Owner: "acme", Repo: "app", Number: "1",
		AliasFP: "alias-old", PrintFP: "fp-prune-old", UpdatedAt: old,
	}).Error; err != nil {
		t.Fatal(err)
	}

	// 逐调用实销 + 已收口预留。
	if err := s.RecordUsageEvent(ctxA, &UsageEvent{
		TaskID: "t-ue-old", InvocationID: "inv-old", Platform: "gitea", Owner: "acme", Repo: "app",
		InputTokens: 5, Status: UsageSettled, OccurredAt: old,
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.db.WithContext(ctxA).Create(&BudgetReservation{
		TaskID: "t-res-old", Platform: "gitea", Owner: "acme", Repo: "app",
		Tokens: 1, Status: ReservationSettled, ExpiresAt: old, CreatedAt: old, UpdatedAt: old,
	}).Error; err != nil {
		t.Fatal(err)
	}

	// 评论投递：tenant-a 超龄 + tenant-b 同 delivery_id 新鲜（不得误删）。
	if err := s.db.WithContext(ctxA).Create(&CommentDelivery{DeliveryID: "del-shared", SeenAt: old}).Error; err != nil {
		t.Fatal(err)
	}
	if err := s.db.WithContext(ctxB).Create(&CommentDelivery{DeliveryID: "del-shared", SeenAt: now}).Error; err != nil {
		t.Fatal(err)
	}

	// 模式信号。
	if err := s.db.WithContext(ctxA).Create(&PatternSignal{
		Platform: "gitea", Owner: "acme", Repo: "app", Plugin: "p", Pattern: "k",
		PatternText: "t", FirstSeenAt: old, LastSeenAt: old,
	}).Error; err != nil {
		t.Fatal(err)
	}

	// merge_operations：超龄终态 + 超龄 pending。
	if err := s.db.WithContext(ctxA).Create(&MergeOp{
		ID: "m-old", Platform: "gitea", Owner: "acme", Repo: "app", Number: "1",
		ExpectedRemoteHead: "sha1", Status: MergeOpMerged, EffectKey: "merge:m-old",
		CreatedAt: old, UpdatedAt: old,
	}).Error; err != nil {
		t.Fatal(err)
	}
	if err := s.db.WithContext(ctxA).Create(&MergeOp{
		ID: "m-pending", Platform: "gitea", Owner: "acme", Repo: "app", Number: "2",
		ExpectedRemoteHead: "sha2", Status: MergeOpPending, EffectKey: "merge:m-pending",
		CreatedAt: old, UpdatedAt: old,
	}).Error; err != nil {
		t.Fatal(err)
	}

	// Outbox 事件。
	if err := s.db.WithContext(ctxA).Create(&OutboxEvent{
		Name: "ev-old", Body: "{}", Type: "task.created", CreatedAt: old,
	}).Error; err != nil {
		t.Fatal(err)
	}

	// 模拟 bootstrap app.Context()：无租户声明（GORM 缺省回落 default）。
	bg := context.Background()
	if n, err := s.PruneQASessions(bg, cutoff); err != nil || n < 1 {
		t.Fatalf("PruneQASessions = (%d,%v), want >=1", n, err)
	}
	if got := countCtx(ctxA, &QASession{}, "session_key = ?", shareKey); got != 0 {
		t.Fatalf("tenant-a 超龄会话未清理: %d", got)
	}
	if got := countCtx(ctxB, &QASession{}, "session_key = ?", shareKey); got != 1 {
		t.Fatalf("tenant-b 新鲜会话被误删: %d", got)
	}

	if n, err := s.PruneStalePrints(bg, cutoff); err != nil || n < 1 {
		t.Fatalf("PruneStalePrints = (%d,%v), want >=1", n, err)
	}
	if got := countCtx(ctxA, &FindingPrint{}, "print = ?", "fp-prune-old"); got != 0 {
		t.Fatalf("tenant-a 超龄指纹未清理: %d", got)
	}

	if n, err := s.PruneUsageEvents(bg, cutoff); err != nil || n < 1 {
		t.Fatalf("PruneUsageEvents = (%d,%v), want >=1", n, err)
	}
	if got := countCtx(ctxA, &UsageEvent{}, "task_id = ?", "t-ue-old"); got != 0 {
		t.Fatalf("tenant-a 超龄 usage_event 未清理: %d", got)
	}
	if got := countCtx(ctxA, &BudgetReservation{}, "task_id = ?", "t-res-old"); got != 0 {
		t.Fatalf("tenant-a 已收口预留未清理: %d", got)
	}

	if n, err := s.PruneCommentDeliveries(bg, cutoff); err != nil || n < 1 {
		t.Fatalf("PruneCommentDeliveries = (%d,%v), want >=1", n, err)
	}
	if got := countCtx(ctxA, &CommentDelivery{}, "delivery_id = ?", "del-shared"); got != 0 {
		t.Fatalf("tenant-a 超龄投递记录未清理: %d", got)
	}
	if got := countCtx(ctxB, &CommentDelivery{}, "delivery_id = ?", "del-shared"); got != 1 {
		t.Fatalf("tenant-b 新鲜投递记录被误删: %d", got)
	}

	if n, err := s.PruneStalePatterns(bg, cutoff); err != nil || n < 1 {
		t.Fatalf("PruneStalePatterns = (%d,%v), want >=1", n, err)
	}
	if got := countCtx(ctxA, &PatternSignal{}, "pattern_key = ?", "k"); got != 0 {
		t.Fatalf("tenant-a 超龄模式信号未清理: %d", got)
	}

	if n, err := s.PruneMergeOps(bg, cutoff); err != nil || n < 1 {
		t.Fatalf("PruneMergeOps = (%d,%v), want >=1", n, err)
	}
	if got := countCtx(ctxA, &MergeOp{}, "id = ?", "m-old"); got != 0 {
		t.Fatalf("tenant-a 超龄 merge_op 未清理: %d", got)
	}
	if n, err := s.ExpireStalePendingMergeOps(bg, time.Hour); err != nil || n < 1 {
		t.Fatalf("ExpireStalePendingMergeOps = (%d,%v), want >=1", n, err)
	}
	var pending MergeOp
	if err := s.db.WithContext(ctxA).Where("id = ?", "m-pending").First(&pending).Error; err != nil {
		t.Fatal(err)
	}
	if pending.Status != MergeOpExpired {
		t.Fatalf("tenant-a 超龄 pending merge_op 应 expired, got %q", pending.Status)
	}

	if n, err := s.PruneOutboxEvents(bg, cutoff); err != nil || n < 1 {
		t.Fatalf("PruneOutboxEvents = (%d,%v), want >=1", n, err)
	}
	if got := countCtx(ctxA, &OutboxEvent{}, "event_id = ?", "ev-old"); got != 0 {
		t.Fatalf("tenant-a 超龄 outbox 事件未清理: %d", got)
	}

	// 启动对账：tenant-a 历史 done 任务补 settled 实销事件，且归属 tenant-a。
	finished := old
	if err := s.db.WithContext(ctxA).Create(&Task{
		ID: "t-reconcile", Kind: "code_review", Platform: "gitea", Owner: "acme", Repo: "rec",
		Number: "3", Status: StatusDone, TokensUsed: 77, CreatedAt: old, FinishedAt: &finished,
	}).Error; err != nil {
		t.Fatal(err)
	}
	if n, err := s.ReconcileUsageEvents(bg); err != nil || n < 1 {
		t.Fatalf("ReconcileUsageEvents = (%d,%v), want >=1", n, err)
	}
	evs, err := s.TaskUsageEvents(ctxA, "t-reconcile")
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) != 1 || evs[0].InputTokens != 77 || evs[0].TenantID != "tenant-a" {
		t.Fatalf("回填事件不符: %+v", evs)
	}
}

func TestPruneStalePrintsKeepsFreshSameFingerprintAcrossPRAndTenant(t *testing.T) {
	s := openTenantTestStore(t)
	ctxA := tenant.NewContext(context.Background(), "tenant-a")
	ctxB := tenant.NewContext(context.Background(), "tenant-b")
	now := time.Now()
	old := now.Add(-48 * time.Hour)
	cutoff := now.Add(-time.Hour)
	const fp = "fp-shared-fingerprint"

	mkPrint := func(ctx context.Context, number, fp string, lastSeen time.Time) *FindingPrint {
		t.Helper()
		row := &FindingPrint{
			Platform: "gitea", Owner: "acme", Repo: "app", Number: number, Print: fp,
			Status: "open", FirstSeenAt: old, LastSeenAt: lastSeen,
		}
		if err := s.db.WithContext(ctx).Create(row).Error; err != nil {
			t.Fatalf("create print: %v", err)
		}
		return row
	}
	staleA := mkPrint(ctxA, "1", fp, old)
	freshA := mkPrint(ctxA, "2", fp, now)
	staleB := mkPrint(ctxB, "1", fp, old)

	mkAlias := func(ctx context.Context, number, aliasFP, printFP string) {
		t.Helper()
		if err := s.db.WithContext(ctx).Create(&PrintAlias{
			Platform: "gitea", Owner: "acme", Repo: "app", Number: number,
			AliasFP: aliasFP, PrintFP: printFP, UpdatedAt: old,
		}).Error; err != nil {
			t.Fatalf("create alias: %v", err)
		}
	}
	mkAlias(ctxA, "1", "alias-stale-a", fp)
	mkAlias(ctxA, "2", "alias-fresh-a", fp)
	mkAlias(ctxB, "1", "alias-stale-b", fp)

	n, err := s.PruneStalePrints(context.Background(), cutoff)
	if err != nil {
		t.Fatalf("PruneStalePrints: %v", err)
	}
	if n != 2 {
		t.Fatalf("PruneStalePrints removed = %d, want 2（仅两个超龄行）", n)
	}

	allCtx := tenant.WithoutScope(context.Background())
	exists := func(model any, where string, args ...any) bool {
		t.Helper()
		var c int64
		if err := s.db.WithContext(allCtx).Model(model).Where(where, args...).Count(&c).Error; err != nil {
			t.Fatal(err)
		}
		return c > 0
	}
	if exists(&FindingPrint{}, "id IN ?", []uint{staleA.ID, staleB.ID}) {
		t.Fatal("超龄指纹行未删除")
	}
	if !exists(&FindingPrint{}, "id = ?", freshA.ID) {
		t.Fatal("其他 PR 的新鲜同指纹行被误删")
	}
	if exists(&PrintAlias{}, "alias_fp = ?", "alias-stale-a") ||
		exists(&PrintAlias{}, "alias_fp = ?", "alias-stale-b") {
		t.Fatal("超龄指纹对应别名未清理")
	}
	if !exists(&PrintAlias{}, "alias_fp = ?", "alias-fresh-a") {
		t.Fatal("新鲜 PR 别名被误删")
	}
}
