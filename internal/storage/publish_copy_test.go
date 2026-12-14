package storage

// publish 事务带工作副本同步的原子性回归（P2-3③ 三域同款：hprofile /
// reviewbot / reviewflow）：CAS 失败时工作副本派生列必须原样不动（不留
// 「工作副本已改写、head 未动」分叉态）；成功时 copy 列与快照/指针同事务生效。

import (
	"context"
	"errors"
	"testing"
)

func TestPublishWithCopyCASFailNoFork(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()

	t.Run("hprofile", func(t *testing.T) {
		hp := &HarnessProfile{TenantID: "default", ID: NewHarnessProfileID(),
			Slug: "copy-hp", Name: "原名", Harness: "codex", CreatedBy: "t"}
		if err := s.CreateHarnessProfile(ctx, hp); err != nil {
			t.Fatal(err)
		}
		if _, err := s.PublishHarnessProfileVersion(ctx, hp.ID, 0, `{"v":1}`, "", "t"); err != nil {
			t.Fatal(err)
		}
		// CAS 失败 + copy：工作副本不得被改写
		_, err := s.PublishHarnessProfileVersionWithCopy(ctx, hp.ID, 99, `{"v":9}`, "", "t",
			&HarnessProfileUpdate{Name: "被篡改", Harness: "evil", SchemaVersion: "x", UpdatedBy: "t"})
		if !errors.Is(err, ErrConflict) {
			t.Fatalf("CAS 应 ErrConflict, got %v", err)
		}
		got, err := s.GetHarnessProfile(ctx, hp.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.Name != "原名" || got.Harness != "codex" || got.CurrentVersion != 1 {
			t.Fatalf("CAS 失败后工作副本被改写（分叉）: name=%s harness=%s v=%d", got.Name, got.Harness, got.CurrentVersion)
		}
		// 成功路径：copy 同事务生效
		if _, err := s.PublishHarnessProfileVersionWithCopy(ctx, hp.ID, 1, `{"v":2}`, "", "t",
			&HarnessProfileUpdate{Name: "新名", Harness: "codex", SchemaVersion: "v1", UpdatedBy: "t"}); err != nil {
			t.Fatal(err)
		}
		got, _ = s.GetHarnessProfile(ctx, hp.ID)
		if got.Name != "新名" || got.CurrentVersion != 2 {
			t.Fatalf("copy 未同事务生效: name=%s v=%d", got.Name, got.CurrentVersion)
		}
	})

	t.Run("reviewbot", func(t *testing.T) {
		rb := &ReviewBot{TenantID: "default", ID: NewReviewBotID(), Slug: "copy-rb",
			Name: "原名", Role: "general", Harness: "codex", CreatedBy: "t"}
		if err := s.CreateReviewBot(ctx, rb); err != nil {
			t.Fatal(err)
		}
		if _, err := s.PublishReviewBotVersion(ctx, rb.ID, 0, `{"v":1}`, "", "t"); err != nil {
			t.Fatal(err)
		}
		_, err := s.PublishReviewBotVersionWithCopy(ctx, rb.ID, 99, `{"v":9}`, "", "t",
			&ReviewBotUpdate{Name: "被篡改", Harness: "evil", SchemaVersion: "x", UpdatedBy: "t"})
		if !errors.Is(err, ErrConflict) {
			t.Fatalf("CAS 应 ErrConflict, got %v", err)
		}
		got, err := s.GetReviewBot(ctx, rb.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.Name != "原名" || got.Harness != "codex" || got.CurrentVersion != 1 {
			t.Fatalf("CAS 失败后工作副本被改写（分叉）: name=%s harness=%s v=%d", got.Name, got.Harness, got.CurrentVersion)
		}
		if _, err := s.PublishReviewBotVersionWithCopy(ctx, rb.ID, 1, `{"v":2}`, "", "t",
			&ReviewBotUpdate{Name: "新名", Role: "general", Harness: "codex", SchemaVersion: "v1", UpdatedBy: "t"}); err != nil {
			t.Fatal(err)
		}
		got, _ = s.GetReviewBot(ctx, rb.ID)
		if got.Name != "新名" || got.CurrentVersion != 2 {
			t.Fatalf("copy 未同事务生效: name=%s v=%d", got.Name, got.CurrentVersion)
		}
	})

	t.Run("reviewflow", func(t *testing.T) {
		wf := &ReviewWorkflow{TenantID: "default", ID: NewReviewWorkflowID(), Slug: "copy-wf",
			Name: "原名", SchemaVersion: "argus.workflow/v1", CreatedBy: "t"}
		if err := s.CreateReviewWorkflow(ctx, wf); err != nil {
			t.Fatal(err)
		}
		if _, err := s.PublishReviewWorkflowVersion(ctx, wf.ID, 0, `{"v":1}`, "", "t"); err != nil {
			t.Fatal(err)
		}
		_, err := s.PublishReviewWorkflowVersionWithCopy(ctx, wf.ID, 99, `{"v":9}`, "", "t",
			&ReviewWorkflowUpdate{Name: "被篡改", ConfigJSON: `{"v":9}`, UpdatedBy: "t"})
		if !errors.Is(err, ErrConflict) {
			t.Fatalf("CAS 应 ErrConflict, got %v", err)
		}
		got, err := s.GetReviewWorkflow(ctx, wf.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.Name != "原名" || got.CurrentVersion != 1 || got.ConfigJSON != `{"v":1}` {
			t.Fatalf("CAS 失败后工作副本被改写（分叉）: name=%s v=%d cfg=%s", got.Name, got.CurrentVersion, got.ConfigJSON)
		}
		if _, err := s.PublishReviewWorkflowVersionWithCopy(ctx, wf.ID, 1, `{"v":2}`, "", "t",
			&ReviewWorkflowUpdate{Name: "新名", SchemaVersion: "argus.workflow/v1", ConfigJSON: `{"v":2}`, UpdatedBy: "t"}); err != nil {
			t.Fatal(err)
		}
		got, _ = s.GetReviewWorkflow(ctx, wf.ID)
		if got.Name != "新名" || got.CurrentVersion != 2 || got.ConfigJSON != `{"v":2}` {
			t.Fatalf("copy 未同事务生效: name=%s v=%d cfg=%s", got.Name, got.CurrentVersion, got.ConfigJSON)
		}
	})
}
