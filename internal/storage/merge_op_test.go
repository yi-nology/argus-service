// merge_op_test.go —— merge_operations 存储面：建查迁移 CAS、阻断发现计数、
// 当前 head 审查任务收窄。
package storage

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func openMergeStore(t *testing.T) *Store {
	t.Helper()
	st, err := Open(filepath.Join(t.TempDir(), "merge.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func TestMergeOpCreateGetTransition(t *testing.T) {
	st := openMergeStore(t)
	ctx := context.Background()

	op := &MergeOp{
		Platform: "gitea", Owner: "acme", Repo: "app", Number: "7",
		ExpectedRemoteHead: "abc123",
		GateJSON:           `{"eligible":true}`,
	}
	if err := st.CreateMergeOp(ctx, op); err != nil {
		t.Fatalf("create: %v", err)
	}
	if op.ID == "" || op.EffectKey == "" || op.Status != MergeOpPending {
		t.Fatalf("factory fields: id=%q key=%q status=%q", op.ID, op.EffectKey, op.Status)
	}
	if op.EffectKey != MergeOpEffectKey(op.ID) {
		t.Fatalf("effect key mismatch: %q", op.EffectKey)
	}

	got, err := st.GetMergeOp(ctx, op.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if got.ExpectedRemoteHead != "abc123" {
		t.Fatalf("head: %q", got.ExpectedRemoteHead)
	}

	// CAS：pending → merged 成功；再迁出失败。
	ok, err := st.TransitionMergeOp(ctx, op.ID, MergeOpPending, MergeOpMerged, "done", `{"state":"merged"}`)
	if err != nil || !ok {
		t.Fatalf("transition: ok=%v err=%v", ok, err)
	}
	ok, err = st.TransitionMergeOp(ctx, op.ID, MergeOpPending, MergeOpFailed, "x", "")
	if err != nil || ok {
		t.Fatalf("terminal should not transition: ok=%v err=%v", ok, err)
	}
	got, _ = st.GetMergeOp(ctx, op.ID)
	if got.Status != MergeOpMerged || got.FinishedAt == nil {
		t.Fatalf("merged state: status=%q finished=%v", got.Status, got.FinishedAt)
	}
}

func TestMergeOpListPendingAndExpire(t *testing.T) {
	st := openMergeStore(t)
	ctx := context.Background()
	op := &MergeOp{Platform: "gitea", Owner: "o", Repo: "r", Number: "1", ExpectedRemoteHead: "h"}
	if err := st.CreateMergeOp(ctx, op); err != nil {
		t.Fatal(err)
	}
	list, err := st.ListPendingMergeOpsByPR(ctx, "gitea", "o", "r", "1")
	if err != nil || len(list) != 1 {
		t.Fatalf("pending list: n=%d err=%v", len(list), err)
	}
	if err := st.db.Exec(`UPDATE merge_operations SET created_at = ? WHERE id = ?`,
		time.Now().Add(-2*time.Hour), op.ID).Error; err != nil {
		t.Fatal(err)
	}
	n, err := st.ExpireStalePendingMergeOps(ctx, time.Hour)
	if err != nil || n != 1 {
		t.Fatalf("expire: n=%d err=%v", n, err)
	}
	got, _ := st.GetMergeOp(ctx, op.ID)
	if got.Status != MergeOpExpired {
		t.Fatalf("status=%q want expired", got.Status)
	}
}

func TestCountBlockingFindingsScopedByTask(t *testing.T) {
	st := openMergeStore(t)
	ctx := context.Background()
	base := FindingPrint{
		Platform: "gitea", Owner: "o", Repo: "r", Number: "9",
		Print: "fpdeadbeef", Severity: "high", Status: PrintOpen,
		LastTaskID: "t-current",
	}
	if err := st.db.Create(&base).Error; err != nil {
		t.Fatal(err)
	}
	old := FindingPrint{
		Platform: "gitea", Owner: "o", Repo: "r", Number: "9",
		Print: "fpcafebabe", Severity: "critical", Status: PrintOpen,
		LastTaskID: "t-old",
	}
	if err := st.db.Create(&old).Error; err != nil {
		t.Fatal(err)
	}
	sup := FindingPrint{
		Platform: "gitea", Owner: "o", Repo: "r", Number: "9",
		Print: "fpsuppress1", Severity: "high", Status: PrintSuppressed,
		LastTaskID: "t-current",
	}
	if err := st.db.Create(&sup).Error; err != nil {
		t.Fatal(err)
	}

	n, err := st.CountBlockingFindings(ctx, "gitea", "o", "r", "9", nil)
	if err != nil || n != 2 {
		t.Fatalf("all: n=%d err=%v", n, err)
	}
	n, err = st.CountBlockingFindings(ctx, "gitea", "o", "r", "9", []string{"t-current"})
	if err != nil || n != 1 {
		t.Fatalf("scoped: n=%d err=%v", n, err)
	}
}

func TestCountBlockingFindingsExcludesHumanDisposed(t *testing.T) {
	st := openMergeStore(t)
	ctx := context.Background()
	// ignored/addressed 人工处置过的高危不再阻断（与 basisAdvice「明确忽略可解锁」同源）
	for _, row := range []FindingPrint{
		{Platform: "gitea", Owner: "o", Repo: "r", Number: "11", Print: "fpignored1", Severity: "critical", Status: PrintOpen, Resolution: "ignored", LastTaskID: "t-1"},
		{Platform: "gitea", Owner: "o", Repo: "r", Number: "11", Print: "fpaddress1", Severity: "high", Status: PrintOpen, Resolution: "addressed", LastTaskID: "t-1"},
		{Platform: "gitea", Owner: "o", Repo: "r", Number: "11", Print: "fpblocking1", Severity: "high", Status: PrintOpen, Resolution: "", LastTaskID: "t-1"},
	} {
		if err := st.db.Create(&row).Error; err != nil {
			t.Fatal(err)
		}
	}
	n, err := st.CountBlockingFindings(ctx, "gitea", "o", "r", "11", []string{"t-1"})
	if err != nil || n != 1 {
		t.Fatalf("human-disposed 应不阻断：n=%d err=%v", n, err)
	}
}

func TestDoneReviewVerdictsForHeadAllTasks(t *testing.T) {
	st := openMergeStore(t)
	ctx := context.Background()
	// 同 head 多审查任务：较早 request_changes 不得被较晚 approve 遮蔽
	for _, row := range []Task{
		{ID: "t-old-rc", Platform: "gitea", Owner: "o", Repo: "r", Number: "12", Kind: "code_review", Status: StatusDone, Verdict: "request_changes", HeadSHA: "h1"},
		{ID: "t-new-ap", Platform: "gitea", Owner: "o", Repo: "r", Number: "12", Kind: "requirement_compliance", Status: StatusDone, Verdict: "approve", HeadSHA: "h1"},
	} {
		if err := st.db.Create(&row).Error; err != nil {
			t.Fatal(err)
		}
	}
	verdicts, err := st.DoneReviewVerdictsForHead(ctx, "gitea", "o", "r", "12", "h1")
	if err != nil {
		t.Fatal(err)
	}
	if len(verdicts) != 2 {
		t.Fatalf("应取全部已完成审查 verdict，got %v", verdicts)
	}
	foundRC := false
	for _, v := range verdicts {
		if v == "request_changes" {
			foundRC = true
		}
	}
	if !foundRC {
		t.Fatalf("request_changes 被遮蔽：%v", verdicts)
	}
}

func TestLatestReviewTaskForHead(t *testing.T) {
	st := openMergeStore(t)
	ctx := context.Background()

	if err := st.CreateTask(ctx, &Task{
		ID: "t-desc", Kind: "describe", Platform: "gitea", Owner: "o", Repo: "r",
		Number: "3", HeadSHA: "h1", Status: StatusDone, Verdict: "approve",
		CreatedAt: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.CreateTask(ctx, &Task{
		ID: "t-run", Kind: "code_review", Platform: "gitea", Owner: "o", Repo: "r",
		Number: "3", HeadSHA: "h1", Status: StatusRunning,
		CreatedAt: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	fin := time.Now()
	if err := st.CreateTask(ctx, &Task{
		ID: "t-done", Kind: "requirement_compliance", Platform: "gitea", Owner: "o", Repo: "r",
		Number: "3", HeadSHA: "h1", Status: StatusDone, Verdict: "request_changes",
		FinishedAt: &fin, CreatedAt: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}

	got, err := st.LatestReviewTaskForHead(ctx, "gitea", "o", "r", "3", "h1")
	if err != nil || got == nil || got.ID != "t-done" {
		t.Fatalf("latest: got=%v err=%v", got, err)
	}
	got, err = st.LatestReviewTaskForHead(ctx, "gitea", "o", "r", "3", "other")
	if err != nil || got != nil {
		t.Fatalf("mismatch should nil: got=%v err=%v", got, err)
	}

	ids, err := st.ReviewTaskIDsForHead(ctx, "gitea", "o", "r", "3", "h1")
	if err != nil || len(ids) != 2 {
		t.Fatalf("ids: %v err=%v", ids, err)
	}
}

// TestMergeOpTransitionLoserNoOverwrite CAS 败方零覆写：输掉 from→to 的那次（行已被
// 抢先迁走）不得回写 result_json/finished_at，否则覆盖胜方终态结果、状态与结果脱钩。
// 用确定性顺序复现（败方带非空 resultJSON）即锁住该不变量，不依赖并发时序。
func TestMergeOpTransitionLoserNoOverwrite(t *testing.T) {
	st := openMergeStore(t)
	ctx := context.Background()

	op := &MergeOp{
		Platform: "gitea", Owner: "acme", Repo: "app", Number: "9",
		ExpectedRemoteHead: "abc123",
	}
	if err := st.CreateMergeOp(ctx, op); err != nil {
		t.Fatalf("create: %v", err)
	}

	// 胜方：pending → merged，落 result_json="winner"。
	ok, err := st.TransitionMergeOp(ctx, op.ID, MergeOpPending, MergeOpMerged, "done", "winner")
	if err != nil || !ok {
		t.Fatalf("winner transition: ok=%v err=%v", ok, err)
	}

	// 败方：pending → failed 已抢不到（状态已 merged），须 ok=false 且零覆写。
	ok, err = st.TransitionMergeOp(ctx, op.ID, MergeOpPending, MergeOpFailed, "x", "loser")
	if err != nil {
		t.Fatalf("loser transition err: %v", err)
	}
	if ok {
		t.Fatalf("loser CAS 应失败，got ok=true")
	}

	got, err := st.GetMergeOp(ctx, op.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if got.Status != MergeOpMerged {
		t.Fatalf("状态应保持胜方 merged，got %q", got.Status)
	}
	if got.ResultJSON != "winner" {
		t.Fatalf("败方不得覆写 result_json：got %q, want %q", got.ResultJSON, "winner")
	}
	if got.FinishedAt == nil {
		t.Fatalf("胜方 finished_at 应已落")
	}
}
