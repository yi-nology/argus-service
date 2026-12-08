// reviewflow_test.go —— V13-a 工作流三表持久化：CRUD/发布 CAS/绑定/软删级联。
package storage

import (
	"context"
	"errors"
	"testing"

	"github.com/oekit/gormx/tenant"

	"github.com/yi-nology/argus/internal/bot"
)

func TestReviewWorkflowCRUDAndPublish(t *testing.T) {
	s := openTestStore(t)
	ctx := tenant.NewContext(context.Background(), "t1")
	wf := NewReviewWorkflow("alice")
	wf.Slug = "wf-a"
	wf.Name = "WF A"
	wf.SchemaVersion = "argus.workflow/v1"
	wf.ConfigJSON = `{"steps":[]}`
	if err := s.CreateReviewWorkflow(ctx, wf); err != nil {
		t.Fatalf("create: %v", err)
	}
	dup := NewReviewWorkflow("alice")
	dup.Slug = "wf-a"
	if err := s.CreateReviewWorkflow(ctx, dup); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate slug: %v", err)
	}
	got, err := s.GetReviewWorkflowBySlug(ctx, "wf-a")
	if err != nil || got.ID != wf.ID || got.Status != bot.StatusDraft {
		t.Fatalf("get by slug: %+v %v", got, err)
	}
	if rows, total, err := s.ListReviewWorkflows(ctx, ListReviewWorkflowsFilter{}); err != nil || total != 1 || len(rows) != 1 {
		t.Fatalf("list: total=%d rows=%d err=%v", total, len(rows), err)
	}
	if err := s.UpdateReviewWorkflow(ctx, wf.ID, ReviewWorkflowUpdate{
		Name: "WF A2", Description: "d", SchemaVersion: "argus.workflow/v1",
		ConfigJSON: `{"steps":[{"id":"a","bot":"b"}]}`, Dirty: true, UpdatedBy: "bob",
	}); err != nil {
		t.Fatalf("update: %v", err)
	}
	v1, err := s.PublishReviewWorkflowVersion(ctx, wf.ID, 0, `{"v":1}`, "first", "alice")
	if err != nil || v1.Version != 1 {
		t.Fatalf("publish v1: %+v %v", v1, err)
	}
	cur, _ := s.GetReviewWorkflow(ctx, wf.ID)
	if cur.CurrentVersion != 1 || cur.Status != bot.StatusPublished || cur.Dirty {
		t.Fatalf("after publish: %+v", cur)
	}
	if _, err := s.PublishReviewWorkflowVersion(ctx, wf.ID, 0, `{}`, "", "alice"); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale publish: %v", err)
	}
	v2, err := s.PublishReviewWorkflowVersion(ctx, wf.ID, 1, `{"v":2}`, "second", "bob")
	if err != nil || v2.Version != 2 {
		t.Fatalf("publish v2: %+v %v", v2, err)
	}
	rows, total, err := s.ListReviewWorkflowVersions(ctx, wf.ID, 10, 0)
	if err != nil || total != 2 || rows[0].Version != 2 || rows[1].Version != 1 {
		t.Fatalf("versions: total=%d rows=%v err=%v", total, rows, err)
	}
	if v, err := s.GetReviewWorkflowVersion(ctx, wf.ID, 1); err != nil || v.ConfigJSON != `{"v":1}` {
		t.Fatalf("get version: %+v %v", v, err)
	}
	if _, err := s.GetReviewWorkflowVersion(ctx, wf.ID, 99); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing version: %v", err)
	}
}

func TestReviewWorkflowBindingAndSoftDelete(t *testing.T) {
	s := openTestStore(t)
	ctx := tenant.NewContext(context.Background(), "t1")
	wf := NewReviewWorkflow("alice")
	wf.Slug = "wf-bind"
	wf.Name = "WF Bind"
	wf.SchemaVersion = "argus.workflow/v1"
	if err := s.CreateReviewWorkflow(ctx, wf); err != nil {
		t.Fatalf("create: %v", err)
	}
	if _, err := s.PublishReviewWorkflowVersion(ctx, wf.ID, 0, `{}`, "", "alice"); err != nil {
		t.Fatalf("publish: %v", err)
	}
	if err := s.UpsertReviewWorkflowBinding(ctx, &ReviewWorkflowBinding{
		WorkflowID: wf.ID, Platform: "gitlab", Owner: "acme", Repo: "r1", Enabled: true, Priority: 3,
	}); err != nil {
		t.Fatalf("bind: %v", err)
	}
	// 幂等 upsert 更新 priority
	if err := s.UpsertReviewWorkflowBinding(ctx, &ReviewWorkflowBinding{
		WorkflowID: wf.ID, Platform: "gitlab", Owner: "acme", Repo: "r1", Enabled: true, Priority: 9,
	}); err != nil {
		t.Fatalf("rebind: %v", err)
	}
	rows, err := s.ListReviewWorkflowBindingsForRepo(ctx, "gitlab", "acme", "r1")
	if err != nil || len(rows) != 1 || rows[0].Priority != 9 {
		t.Fatalf("repo bindings: %+v %v", rows, err)
	}
	if err := s.SoftDeleteReviewWorkflow(ctx, wf.ID); err != nil {
		t.Fatalf("soft delete: %v", err)
	}
	if _, err := s.GetReviewWorkflow(ctx, wf.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted should be not found: %v", err)
	}
	if rows, err := s.ListReviewWorkflowBindingsForRepo(ctx, "gitlab", "acme", "r1"); err != nil || len(rows) != 0 {
		t.Fatalf("binding should be disabled: %d %v", len(rows), err)
	}
	if rows, err := s.ListReviewWorkflowBindings(ctx, wf.ID); err != nil || len(rows) != 1 || rows[0].Enabled {
		t.Fatalf("binding row retained disabled: %+v %v", rows, err)
	}
	if _, total, err := s.ListReviewWorkflowVersions(ctx, wf.ID, 10, 0); err != nil || total != 1 {
		t.Fatalf("versions retained: total=%d err=%v", total, err)
	}
}

func TestReviewWorkflowTenantIsolation(t *testing.T) {
	s := openTestStore(t)
	ctxA := tenant.NewContext(context.Background(), "ta")
	ctxB := tenant.NewContext(context.Background(), "tb")
	wf := NewReviewWorkflow("alice")
	wf.Slug = "same-slug"
	wf.Name = "A"
	wf.SchemaVersion = "argus.workflow/v1"
	if err := s.CreateReviewWorkflow(ctxA, wf); err != nil {
		t.Fatalf("create A: %v", err)
	}
	if _, err := s.GetReviewWorkflow(ctxB, wf.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross tenant get: %v", err)
	}
	other := NewReviewWorkflow("bob")
	other.Slug = "same-slug"
	other.Name = "B"
	other.SchemaVersion = "argus.workflow/v1"
	if err := s.CreateReviewWorkflow(ctxB, other); err != nil {
		t.Fatalf("same slug other tenant should pass: %v", err)
	}
}
