package storage

import (
	"context"
	"errors"
	"testing"

	"github.com/yi-nology/argus/internal/tenant"
)

func TestReviewBotBinding(t *testing.T) {
	s := openTestStore(t)
	ctx := tenant.NewContext(context.Background(), "t1")
	rb := newTestReviewBot("bindable")
	if err := s.CreateReviewBot(ctx, rb); err != nil {
		t.Fatalf("create bot: %v", err)
	}
	b := &ReviewBotBinding{
		BotID: rb.ID, Platform: "github", Owner: "acme", Repo: "svc",
		Enabled: true, Priority: 1, CreatedBy: "alice",
	}
	if err := s.UpsertReviewBotBinding(ctx, b); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	rows, err := s.ListReviewBotBindings(ctx, rb.ID)
	if err != nil || len(rows) != 1 {
		t.Fatalf("list bindings: n=%d err=%v", len(rows), err)
	}
	if rows[0].Platform != "github" || rows[0].Priority != 1 {
		t.Fatalf("binding=%+v", rows[0])
	}
	// 同坐标幂等：更新 priority，不新增行
	b.Priority = 5
	if err := s.UpsertReviewBotBinding(ctx, b); err != nil {
		t.Fatalf("upsert2: %v", err)
	}
	rows, _ = s.ListReviewBotBindings(ctx, rb.ID)
	if len(rows) != 1 || rows[0].Priority != 5 {
		t.Fatalf("idempotent upsert: %+v", rows)
	}
	repoRows, err := s.ListReviewBotBindingsForRepo(ctx, "github", "acme", "svc")
	if err != nil || len(repoRows) != 1 {
		t.Fatalf("repo bindings: n=%d err=%v", len(repoRows), err)
	}
	// 其他仓库无绑定
	if other, _ := s.ListReviewBotBindingsForRepo(ctx, "github", "acme", "other"); len(other) != 0 {
		t.Fatalf("other repo bindings: %+v", other)
	}
	// 跨租户不可见
	ctxB := tenant.NewContext(context.Background(), "tb")
	if other, _ := s.ListReviewBotBindings(ctxB, rb.ID); len(other) != 0 {
		t.Fatalf("cross-tenant bindings leaked: %+v", other)
	}
	// 解除
	if err := s.DeleteReviewBotBinding(ctx, rb.ID, "github", "acme", "svc"); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if err := s.DeleteReviewBotBinding(ctx, rb.ID, "github", "acme", "svc"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second delete: %v", err)
	}
}
