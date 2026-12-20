package storage

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func openAtomicTestStore(t *testing.T) *Store {
	t.Helper()
	st, err := Open(filepath.Join(t.TempDir(), "atomic.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func TestTransitionMergeOpAtomicFieldsAndConfirmedAtPreserved(t *testing.T) {
	st := openAtomicTestStore(t)
	ctx := context.Background()
	op := &MergeOp{
		Platform: "github", Owner: "acme", Repo: "app", Number: "1",
		ExpectedRemoteHead: "sha1",
	}
	if err := st.CreateMergeOp(ctx, op); err != nil {
		t.Fatal(err)
	}

	ok, err := st.TransitionMergeOp(ctx, op.ID, MergeOpPending, MergeOpUncertain, "timeout", `{"step":1}`)
	if err != nil || !ok {
		t.Fatalf("pending->uncertain: ok=%v err=%v", ok, err)
	}
	got1, err := st.GetMergeOp(ctx, op.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got1.ResultJSON != `{"step":1}` || got1.ConfirmedAt == nil || got1.FinishedAt != nil {
		t.Fatalf("uncertain 态字段不符: %+v", got1)
	}
	firstConfirmed := *got1.ConfirmedAt

	time.Sleep(15 * time.Millisecond)
	ok, err = st.TransitionMergeOp(ctx, op.ID, MergeOpUncertain, MergeOpMerged, "", `{"merged":true}`)
	if err != nil || !ok {
		t.Fatalf("uncertain->merged: ok=%v err=%v", ok, err)
	}
	got2, err := st.GetMergeOp(ctx, op.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got2.ResultJSON != `{"merged":true}` || got2.FinishedAt == nil {
		t.Fatalf("merged 终态缺少 result_json/finished_at: %+v", got2)
	}
	if !got2.ConfirmedAt.Equal(firstConfirmed) {
		t.Fatalf("confirmed_at 应保留首次受理时刻: got=%v want=%v", got2.ConfirmedAt, firstConfirmed)
	}
}

func TestSaveQASessionCasFirstInsertAndCas(t *testing.T) {
	st := openAtomicTestStore(t)
	ctx := context.Background()

	ok, err := st.SaveQASessionCas(ctx, &QASession{
		SessionKey: "pr:1", HistoryJSON: `[{"question":"q1","answer":"a1"}]`, Summary: "s1",
	}, time.Time{}, false)
	if err != nil || !ok {
		t.Fatalf("首次插入应成功: ok=%v err=%v", ok, err)
	}
	sess, err := st.GetQASession(ctx, "pr:1", time.Hour)
	if err != nil || sess == nil {
		t.Fatalf("读取会话失败: sess=%v err=%v", sess, err)
	}
	// 旧时间戳 CAS 写应返回 (false, nil) 且不覆盖既有内容。
	ok, err = st.SaveQASessionCas(ctx, &QASession{
		SessionKey: "pr:1", HistoryJSON: `[{"question":"q2","answer":"a2"}]`, Summary: "s2",
	}, sess.UpdatedAt.Add(-time.Minute), true)
	if err != nil || ok {
		t.Fatalf("过期 CAS 应返回 false,nil: ok=%v err=%v", ok, err)
	}
	fresh, _ := st.GetQASession(ctx, "pr:1", time.Hour)
	if fresh.HistoryJSON != `[{"question":"q1","answer":"a1"}]` {
		t.Fatalf("过期 CAS 不得覆盖历史: %s", fresh.HistoryJSON)
	}
	// 匹配时间戳 CAS 写应成功。
	ok, err = st.SaveQASessionCas(ctx, &QASession{
		SessionKey: "pr:1", HistoryJSON: `[{"question":"q1","answer":"a1"},{"question":"q2","answer":"a2"}]`, Summary: "s2",
	}, fresh.UpdatedAt, true)
	if err != nil || !ok {
		t.Fatalf("匹配 CAS 应成功: ok=%v err=%v", ok, err)
	}
}

func TestRequestTaskCancelReleasesReservationAtomically(t *testing.T) {
	st := openAtomicTestStore(t)
	ctx := context.Background()
	task := NewTask("code_review", "github", "acme", "app", "12")
	if err := st.CreateTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ReserveRepoBudget(ctx, ReserveInput{
		TaskID: task.ID, Platform: task.Platform, Owner: task.Owner, Repo: task.Repo,
		TaskBudget: 100, QuotaBudget: 500,
	}); err != nil {
		t.Fatal(err)
	}

	res, err := st.RequestTaskCancel(ctx, task.ID, "stop")
	if err != nil || !res.Cancelled || res.Status != StatusFailed {
		t.Fatalf("cancel 失败: %+v err=%v", res, err)
	}
	var row BudgetReservation
	if err := st.db.Where("task_id = ?", task.ID).First(&row).Error; err != nil {
		t.Fatalf("查预留失败: %v", err)
	}
	if row.Status != ReservationReleased {
		t.Fatalf("终止任务应同步释放预算预留，got %q", row.Status)
	}
}
