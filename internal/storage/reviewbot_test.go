package storage

import (
	"context"
	"errors"
	"testing"

	"github.com/yi-nology/argus/internal/bot"
	"github.com/yi-nology/argus/internal/tenant"
)

func newTestReviewBot(slug string) *ReviewBot {
	rb := NewReviewBot("alice")
	rb.Slug = slug
	rb.Name = "Reviewer"
	rb.Role = bot.RoleGeneral
	rb.Harness = "codex"
	rb.ExecutionMode = bot.ExecutionNative
	rb.GateMode = bot.GateAdvisory
	rb.SkillRefsJSON = "[]"
	rb.TriggersJSON = "{}"
	rb.ExecutionJSON = `{"timeout_seconds":900,"sandbox":"readonly","max_review_n":1}`
	return rb
}

func TestReviewBotCRUD(t *testing.T) {
	s := openTestStore(t)
	ctx := tenant.NewContext(context.Background(), "t1")

	rb := newTestReviewBot("general-reviewer")
	if err := s.CreateReviewBot(ctx, rb); err != nil {
		t.Fatalf("create: %v", err)
	}
	if rb.TenantID != "t1" {
		t.Fatalf("tenant callback not applied: %q", rb.TenantID)
	}
	got, err := s.GetReviewBot(ctx, rb.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if got.Slug != rb.Slug || got.Status != bot.StatusDraft || got.CurrentVersion != 0 {
		t.Fatalf("unexpected bot: %+v", got)
	}
	bySlug, err := s.GetReviewBotBySlug(ctx, rb.Slug)
	if err != nil || bySlug.ID != rb.ID {
		t.Fatalf("get by slug: %v", err)
	}
	rows, total, err := s.ListReviewBots(ctx, ListReviewBotsFilter{Status: bot.StatusDraft})
	if err != nil || total != 1 || len(rows) != 1 {
		t.Fatalf("list: total=%d rows=%d err=%v", total, len(rows), err)
	}
	// 过滤未命中
	if rows, total, err = s.ListReviewBots(ctx, ListReviewBotsFilter{Role: bot.RoleSecurity}); err != nil || total != 0 || len(rows) != 0 {
		t.Fatalf("filter role: total=%d rows=%d err=%v", total, len(rows), err)
	}

	upd := ReviewBotUpdate{
		Name: "Renamed", Description: "d", Role: bot.RoleSecurity, Harness: "claude",
		ExecutionMode: bot.ExecutionDelegated, GateMode: bot.GateBlocking,
		Instructions: "check", SkillRefsJSON: "[]", TriggersJSON: "{}",
		ExecutionJSON: "{}", Model: "", SchemaVersion: bot.SchemaV1,
		Dirty: true, UpdatedBy: "bob",
	}
	if err := s.UpdateReviewBot(ctx, rb.ID, upd); err != nil {
		t.Fatalf("update: %v", err)
	}
	got, err = s.GetReviewBot(ctx, rb.ID)
	if err != nil {
		t.Fatalf("get after update: %v", err)
	}
	if got.Name != "Renamed" || got.Harness != "claude" || !got.Dirty || got.UpdatedBy != "bob" {
		t.Fatalf("update not applied: %+v", got)
	}

	if err := s.SoftDeleteReviewBot(ctx, rb.ID); err != nil {
		t.Fatalf("soft delete: %v", err)
	}
	if _, err := s.GetReviewBot(ctx, rb.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted bot should be not found, got %v", err)
	}
	if _, total, err := s.ListReviewBots(ctx, ListReviewBotsFilter{}); err != nil || total != 0 {
		t.Fatalf("deleted bot still listed: total=%d err=%v", total, err)
	}
	// 幂等再删：行已软删，RowsAffected=0 且不存在 → ErrNotFound（可接受）。
	if err := s.SoftDeleteReviewBot(ctx, rb.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second delete: %v", err)
	}
}

func TestReviewBotSlugConflictAndTenant(t *testing.T) {
	s := openTestStore(t)
	ctxA := tenant.NewContext(context.Background(), "ta")
	ctxB := tenant.NewContext(context.Background(), "tb")

	if err := s.CreateReviewBot(ctxA, newTestReviewBot("shared-slug")); err != nil {
		t.Fatalf("create A: %v", err)
	}
	if err := s.CreateReviewBot(ctxA, newTestReviewBot("shared-slug")); !errors.Is(err, ErrConflict) {
		t.Fatalf("same tenant duplicate slug: %v", err)
	}
	// 跨租户同 slug 合法
	if err := s.CreateReviewBot(ctxB, newTestReviewBot("shared-slug")); err != nil {
		t.Fatalf("create B: %v", err)
	}

	// 租户隔离：B 看不到 A 的行
	rbA, err := s.GetReviewBotBySlug(ctxA, "shared-slug")
	if err != nil {
		t.Fatalf("get A: %v", err)
	}
	if _, err := s.GetReviewBot(ctxB, rbA.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-tenant get should be not found, got %v", err)
	}
	if _, total, err := s.ListReviewBots(ctxB, ListReviewBotsFilter{}); err != nil || total != 1 {
		t.Fatalf("tenant B list total=%d err=%v", total, err)
	}
	// 模糊查询的 OR 必须被括号围住，不能逃出租户谓词。
	if _, total, err := s.ListReviewBots(ctxB, ListReviewBotsFilter{Query: "shared"}); err != nil || total != 1 {
		t.Fatalf("tenant B query total=%d err=%v", total, err)
	}
}

func TestReviewBotPublishVersion(t *testing.T) {
	s := openTestStore(t)
	ctx := tenant.NewContext(context.Background(), "t1")
	rb := newTestReviewBot("publisher")
	if err := s.CreateReviewBot(ctx, rb); err != nil {
		t.Fatalf("create: %v", err)
	}

	v1, err := s.PublishReviewBotVersion(ctx, rb.ID, 0, `{"schema_version":"argus.bot/v1"}`, "first", "alice")
	if err != nil {
		t.Fatalf("publish v1: %v", err)
	}
	if v1.Version != 1 || v1.BotID != rb.ID || v1.TenantID != "t1" {
		t.Fatalf("unexpected v1: %+v", v1)
	}
	got, err := s.GetReviewBot(ctx, rb.ID)
	if err != nil {
		t.Fatalf("get bot: %v", err)
	}
	if got.CurrentVersion != 1 || got.Status != bot.StatusPublished || got.Dirty {
		t.Fatalf("bot after publish: %+v", got)
	}

	// 陈旧 expectedCurrent → 冲突
	if _, err := s.PublishReviewBotVersion(ctx, rb.ID, 0, `{}`, "", "alice"); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale publish: %v", err)
	}
	v2, err := s.PublishReviewBotVersion(ctx, rb.ID, 1, `{"schema_version":"argus.bot/v1","v":2}`, "second", "bob")
	if err != nil {
		t.Fatalf("publish v2: %v", err)
	}
	if v2.Version != 2 {
		t.Fatalf("v2 version = %d", v2.Version)
	}

	rows, total, err := s.ListReviewBotVersions(ctx, rb.ID, 10, 0)
	if err != nil || total != 2 || len(rows) != 2 {
		t.Fatalf("versions: total=%d rows=%d err=%v", total, len(rows), err)
	}
	if rows[0].Version != 2 || rows[1].Version != 1 {
		t.Fatalf("versions order: %d,%d", rows[0].Version, rows[1].Version)
	}
	ver1, err := s.GetReviewBotVersion(ctx, rb.ID, 1)
	if err != nil || ver1.ConfigJSON != `{"schema_version":"argus.bot/v1"}` {
		t.Fatalf("get version 1: %v %+v", err, ver1)
	}
	if _, err := s.GetReviewBotVersion(ctx, rb.ID, 99); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing version: %v", err)
	}

	// 空快照拒绝
	if _, err := s.PublishReviewBotVersion(ctx, rb.ID, 2, " ", "", "alice"); err == nil {
		t.Fatal("empty config should be rejected")
	}
	// 不存在的 bot
	if _, err := s.PublishReviewBotVersion(ctx, "missing", 0, `{}`, "", "alice"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing bot publish: %v", err)
	}
}

func TestReviewBotUpdateMissing(t *testing.T) {
	s := openTestStore(t)
	ctx := tenant.NewContext(context.Background(), "t1")
	if err := s.UpdateReviewBot(ctx, "missing", ReviewBotUpdate{SchemaVersion: bot.SchemaV1}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("update missing: %v", err)
	}
	if err := s.SoftDeleteReviewBot(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("delete missing: %v", err)
	}
	if _, err := s.GetReviewBot(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("get missing: %v", err)
	}
}

// V12 设计 §9：软删除级联停用绑定（行保留，不物理删）——避免删除 Bot 后
// 仓库绑定仍被分派读取，导致该仓所有任务 fail-closed。
func TestReviewBotSoftDeleteDisablesBindings(t *testing.T) {
	s := openTestStore(t)
	ctx := tenant.NewContext(context.Background(), "t1")
	rb := newTestReviewBot("bound")
	if err := s.CreateReviewBot(ctx, rb); err != nil {
		t.Fatalf("create: %v", err)
	}
	if _, err := s.PublishReviewBotVersion(ctx, rb.ID, 0, `{"schema_version":"argus.bot/v1"}`, "", "alice"); err != nil {
		t.Fatalf("publish: %v", err)
	}
	if err := s.UpsertReviewBotBinding(ctx, &ReviewBotBinding{
		BotID: rb.ID, Platform: "github", Owner: "acme", Repo: "r1", Enabled: true, Priority: 5,
	}); err != nil {
		t.Fatalf("bind: %v", err)
	}
	if rows, err := s.ListReviewBotBindingsForRepo(ctx, "github", "acme", "r1"); err != nil || len(rows) != 1 {
		t.Fatalf("pre-delete bindings: %d %v", len(rows), err)
	}
	if err := s.SoftDeleteReviewBot(ctx, rb.ID); err != nil {
		t.Fatalf("soft delete: %v", err)
	}
	// 分派面不再命中。
	if rows, err := s.ListReviewBotBindingsForRepo(ctx, "github", "acme", "r1"); err != nil || len(rows) != 0 {
		t.Fatalf("bindings should be disabled after delete: %d %v", len(rows), err)
	}
	// 审计面保留行且 enabled=false。
	rows, err := s.ListReviewBotBindings(ctx, rb.ID)
	if err != nil || len(rows) != 1 || rows[0].Enabled {
		t.Fatalf("binding row should stay disabled: %+v %v", rows, err)
	}
	// 版本历史保留。
	if _, total, err := s.ListReviewBotVersions(ctx, rb.ID, 10, 0); err != nil || total != 1 {
		t.Fatalf("versions after delete: total=%d err=%v", total, err)
	}
}
