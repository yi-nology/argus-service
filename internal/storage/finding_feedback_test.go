package storage

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/yi-nology/argus/internal/tenant"
)

func openFeedbackStore(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "feedback.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func TestFindingFeedbackUpsertListSummarizeDelete(t *testing.T) {
	s := openFeedbackStore(t)
	ctx := tenant.NewContext(context.Background(), "t1")
	fb := &FindingFeedback{
		Platform: "gitea", Owner: "acme", Repo: "app", Number: "7", TaskID: "t-1",
		FindingFP: "deadbeef1234", Bot: "bot-strong", Harness: "correctness",
		Label: "false_positive", Note: "误报", Annotator: "alice",
	}
	if err := s.UpsertFindingFeedback(ctx, fb); err != nil {
		t.Fatalf("Upsert: %v", err)
	}
	if fb.ID == "" || fb.TenantID != "t1" || fb.CreatedAt.IsZero() {
		t.Fatalf("写入后字段不符: %+v", fb)
	}
	origID := fb.ID
	// 同租户+仓+指纹再次标注 → 更新而非新增
	fb2 := &FindingFeedback{
		Platform: "gitea", Owner: "acme", Repo: "app", FindingFP: "deadbeef1234",
		Bot: "bot-strong", Harness: "correctness", Label: "true_positive", Note: "改判", Annotator: "bob",
	}
	if err := s.UpsertFindingFeedback(ctx, fb2); err != nil {
		t.Fatalf("Upsert 2: %v", err)
	}
	if fb2.ID != origID {
		t.Fatalf("二次标注应复用既有 ID: got %q want %q", fb2.ID, origID)
	}
	rows, err := s.ListFindingFeedback(ctx, FeedbackFilter{Platform: "gitea", Owner: "acme", Repo: "app"})
	if err != nil || len(rows) != 1 {
		t.Fatalf("List rows=%d err=%v", len(rows), err)
	}
	if rows[0].Label != "true_positive" || rows[0].Note != "改判" || rows[0].Annotator != "bob" {
		t.Fatalf("更新未生效: %+v", rows[0])
	}
	// 写第二条用于过滤与聚合
	if err := s.UpsertFindingFeedback(ctx, &FindingFeedback{
		Platform: "gitea", Owner: "acme", Repo: "app", FindingFP: "cafebabe0001",
		Bot: "bot-fast", Harness: "correctness", Label: "false_positive", Annotator: "alice",
	}); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetFindingFeedback(ctx, origID)
	if err != nil || got.FindingFP != "deadbeef1234" {
		t.Fatalf("Get: %+v err=%v", got, err)
	}
	if _, err := s.GetFindingFeedback(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("不存在应返回 ErrNotFound: %v", err)
	}
	filtered, err := s.ListFindingFeedback(ctx, FeedbackFilter{Platform: "gitea", Owner: "acme", Repo: "app", Label: "false_positive"})
	if err != nil || len(filtered) != 1 || filtered[0].Bot != "bot-fast" {
		t.Fatalf("label 过滤不符: %+v err=%v", filtered, err)
	}
	byBot, err := s.ListFindingFeedback(ctx, FeedbackFilter{Bot: "bot-strong"})
	if err != nil || len(byBot) != 1 {
		t.Fatalf("bot 过滤不符: %+v err=%v", byBot, err)
	}
	byHarness, err := s.ListFindingFeedback(ctx, FeedbackFilter{Harness: "correctness"})
	if err != nil || len(byHarness) != 2 {
		t.Fatalf("harness 过滤不符: %d", len(byHarness))
	}
	if err := s.UpsertFindingFeedback(ctx, &FindingFeedback{
		Platform: "gitea", Owner: "acme", Repo: "other", FindingFP: "f1", Bot: "bot-strong",
		Harness: "security", Label: "false_positive",
	}); err != nil {
		t.Fatal(err)
	}
	sum, err := s.SummarizeFindingFeedback(ctx, FeedbackFilter{Platform: "gitea", Owner: "acme"})
	if err != nil || len(sum) != 3 {
		t.Fatalf("聚合行=%d err=%v: %+v", len(sum), err, sum)
	}
	if sum[0].Bot != "bot-fast" || sum[0].Label != "false_positive" || sum[0].Count != 1 {
		t.Fatalf("聚合排序/计数不符: %+v", sum)
	}
	sumBot, err := s.SummarizeFindingFeedback(ctx, FeedbackFilter{Bot: "bot-strong"})
	if err != nil || len(sumBot) != 2 {
		t.Fatalf("聚合 bot 过滤不符: %+v err=%v", sumBot, err)
	}
	deleted, err := s.DeleteFindingFeedback(ctx, origID)
	if err != nil || !deleted {
		t.Fatalf("Delete: deleted=%v err=%v", deleted, err)
	}
	deleted, err = s.DeleteFindingFeedback(ctx, origID)
	if err != nil || deleted {
		t.Fatalf("重复删除应 false,nil: deleted=%v err=%v", deleted, err)
	}
	if _, err := s.GetFindingFeedback(ctx, origID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("删除后应 ErrNotFound: %v", err)
	}
}

func TestFindingFeedbackValidationAndTenantIsolation(t *testing.T) {
	s := openFeedbackStore(t)
	if err := s.UpsertFindingFeedback(context.Background(), nil); err == nil {
		t.Fatal("nil 应报错")
	}
	if err := s.UpsertFindingFeedback(context.Background(), &FindingFeedback{Platform: "gitea"}); err == nil {
		t.Fatal("缺字段应报错")
	}
	ctxA := tenant.NewContext(context.Background(), "tenant-a")
	ctxB := tenant.NewContext(context.Background(), "tenant-b")
	// 同仓同指纹跨租户各自独立（唯一键含 tenant_id）
	fbA := &FindingFeedback{Platform: "gitea", Owner: "acme", Repo: "app", FindingFP: "samefp", Label: "false_positive"}
	fbB := &FindingFeedback{Platform: "gitea", Owner: "acme", Repo: "app", FindingFP: "samefp", Label: "true_positive"}
	if err := s.UpsertFindingFeedback(ctxA, fbA); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertFindingFeedback(ctxB, fbB); err != nil {
		t.Fatal(err)
	}
	if fbA.ID == fbB.ID {
		t.Fatalf("跨租户 ID 不应相同: %q", fbA.ID)
	}
	rowsA, err := s.ListFindingFeedback(ctxA, FeedbackFilter{})
	if err != nil || len(rowsA) != 1 || rowsA[0].Label != "false_positive" {
		t.Fatalf("租户 A 只见自己的行: %+v err=%v", rowsA, err)
	}
	rowsB, err := s.ListFindingFeedback(ctxB, FeedbackFilter{})
	if err != nil || len(rowsB) != 1 || rowsB[0].Label != "true_positive" {
		t.Fatalf("租户 B 只见自己的行: %+v err=%v", rowsB, err)
	}
	if _, err := s.GetFindingFeedback(ctxB, fbA.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("跨租户按 ID 读取应 ErrNotFound: %v", err)
	}
	deleted, err := s.DeleteFindingFeedback(ctxB, fbA.ID)
	if err != nil || deleted {
		t.Fatalf("跨租户删除不应生效: deleted=%v err=%v", deleted, err)
	}
	sumA, err := s.SummarizeFindingFeedback(ctxA, FeedbackFilter{})
	if err != nil || len(sumA) != 1 {
		t.Fatalf("租户 A 聚合只含本租户: %+v err=%v", sumA, err)
	}
}
