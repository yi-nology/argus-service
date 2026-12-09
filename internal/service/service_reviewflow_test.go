// service_reviewflow_test.go —— V13-a 工作流注册面：校验链/信任锚/版本/绑定互斥。
package service

import (
	"context"
	"encoding/json"
	"testing"

	argus "github.com/yi-nology/argus/biz/model/argus"
	"github.com/yi-nology/argus/internal/bot"
	"github.com/yi-nology/argus/internal/reviewflow"
)

func workflowBody(t *testing.T, slug string, steps ...reviewflow.Step) []byte {
	t.Helper()
	cfg := reviewflow.Config{
		SchemaVersion: reviewflow.SchemaV1,
		Slug:          slug,
		Name:          "WF " + slug,
		Description:   "test",
		Steps:         steps,
	}
	cfg.Normalize()
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func mustCreateWorkflow(t *testing.T, s *Service, ctx context.Context, body []byte) *argus.ReviewWorkflow {
	t.Helper()
	resp, status := s.CreateReviewWorkflow(ctx, body)
	if status != 200 {
		t.Fatalf("create workflow status=%d resp=%v", status, resp)
	}
	return resp.(*argus.CreateReviewWorkflowResponse).Workflow
}

func TestReviewWorkflowCreateAndTrustAnchor(t *testing.T) {
	s := reviewBotTestService(t)
	admin := adminCtx()
	botA := mustCreateReviewBot(t, s, admin, reviewBotBody(t, "wf-a", "codex", bot.RoleGeneral, bot.ExecutionNative, bot.GateAdvisory, nil))
	botB := mustCreateReviewBot(t, s, admin, reviewBotBody(t, "wf-b", "codex", bot.RoleGeneral, bot.ExecutionNative, bot.GateAdvisory, nil))
	if _, status := s.PublishReviewBot(admin, botA.ID, "v1"); status != 200 {
		t.Fatalf("publish botA=%d", status)
	}
	if _, status := s.PublishReviewBot(admin, botB.ID, "v1"); status != 200 {
		t.Fatalf("publish botB=%d", status)
	}

	wf := mustCreateWorkflow(t, s, admin, workflowBody(t, "wf-created",
		reviewflow.Step{ID: "a", Bot: "wf-a"},
		reviewflow.Step{ID: "b", Bot: "wf-b", Needs: []string{"a"}}))
	if wf.ID == "" || wf.Status != bot.StatusDraft || wf.CurrentVersion != 0 {
		t.Fatalf("unexpected workflow: %+v", wf)
	}
	// 未知 Bot
	if _, status := s.CreateReviewWorkflow(admin, workflowBody(t, "wf-bad",
		reviewflow.Step{ID: "a", Bot: "ghost-bot"})); status != 400 {
		t.Fatalf("unknown bot status=%d", status)
	}
	// 未发布 Bot
	if _, status := s.CreateReviewWorkflow(admin, workflowBody(t, "wf-draft",
		reviewflow.Step{ID: "a", Bot: "wf-a"})); status != 200 {
		t.Fatalf("published bot should pass: %d", status)
	}
	// delegated Bot 可作为步骤（V13-c：Harness 委派执行）
	del := mustCreateReviewBot(t, s, admin, reviewBotBody(t, "wf-del", "codex", bot.RoleGeneral, bot.ExecutionDelegated, bot.GateAdvisory, nil))
	if _, status := s.PublishReviewBot(admin, del.ID, "v1"); status != 200 {
		t.Fatalf("publish delegated=%d", status)
	}
	if _, status := s.CreateReviewWorkflow(admin, workflowBody(t, "wf-del-use",
		reviewflow.Step{ID: "a", Bot: "wf-del"})); status != 200 {
		t.Fatalf("delegated step status=%d", status)
	}
}

func TestReviewWorkflowPublishRollbackCloneExportImport(t *testing.T) {
	s := reviewBotTestService(t)
	admin := adminCtx()
	b := mustCreateReviewBot(t, s, admin, reviewBotBody(t, "wf-pub-bot", "codex", bot.RoleGeneral, bot.ExecutionNative, bot.GateAdvisory, nil))
	if _, status := s.PublishReviewBot(admin, b.ID, "v1"); status != 200 {
		t.Fatal(status)
	}
	wf := mustCreateWorkflow(t, s, admin, workflowBody(t, "wf-life", reviewflow.Step{ID: "a", Bot: "wf-pub-bot"}))
	if _, status := s.PublishReviewWorkflow(admin, wf.ID, "v1"); status != 200 {
		t.Fatalf("publish=%d", status)
	}
	// slug 不可变更
	if _, status := s.UpdateReviewWorkflow(admin, wf.ID, workflowBody(t, "wf-renamed",
		reviewflow.Step{ID: "a", Bot: "wf-pub-bot"})); status != 400 {
		t.Fatalf("slug change status=%d", status)
	}
	// 更新后 dirty
	resp, status := s.UpdateReviewWorkflow(admin, wf.ID, workflowBody(t, "wf-life",
		reviewflow.Step{ID: "a", Bot: "wf-pub-bot", When: reviewflow.When{Paths: []string{"**/*.go"}}}))
	if status != 200 {
		t.Fatalf("update=%d %v", status, resp)
	}
	upd := resp.(*argus.UpdateReviewWorkflowResponse).Workflow
	if !upd.Dirty || upd.CurrentVersion != 1 {
		t.Fatalf("dirty/version: %+v", upd)
	}
	if _, status := s.PublishReviewWorkflow(admin, wf.ID, "v2"); status != 200 {
		t.Fatalf("publish v2=%d", status)
	}
	if _, status := s.RollbackReviewWorkflow(admin, wf.ID, 1, "back"); status != 200 {
		t.Fatalf("rollback=%d", status)
	}
	// 克隆
	if resp, status := s.CloneReviewWorkflow(admin, wf.ID, "wf-life-c", "clone"); status != 200 {
		t.Fatalf("clone=%d %v", status, resp)
	}
	// 导出/导入
	resp, status = s.ExportReviewWorkflow(admin, wf.ID)
	if status != 200 {
		t.Fatalf("export=%d", status)
	}
	exported := resp.(*argus.ExportReviewWorkflowResponse).ConfigJSON
	if resp, status := s.ImportReviewWorkflow(admin, []byte(exported), "wf-life-imp", ""); status != 200 {
		t.Fatalf("import=%d %v", status, resp)
	}
	if _, status := s.ListReviewWorkflowTemplates(admin); status != 200 {
		t.Fatalf("templates=%d", status)
	}
	if _, status := s.ListReviewWorkflowVersions(admin, wf.ID, 10, 0); status != 200 {
		t.Fatalf("versions=%d", status)
	}
}

func TestReviewWorkflowBindingMutualExclusion(t *testing.T) {
	s := reviewBotTestService(t)
	admin := adminCtx()
	b := mustCreateReviewBot(t, s, admin, reviewBotBody(t, "wf-bind-bot", "codex", bot.RoleGeneral, bot.ExecutionNative, bot.GateAdvisory, nil))
	if _, status := s.PublishReviewBot(admin, b.ID, "v1"); status != 200 {
		t.Fatal(status)
	}
	wf := mustCreateWorkflow(t, s, admin, workflowBody(t, "wf-bind", reviewflow.Step{ID: "a", Bot: "wf-bind-bot"}))
	if _, status := s.PublishReviewWorkflow(admin, wf.ID, "v1"); status != 200 {
		t.Fatal(status)
	}
	// 先绑 Bot → workflow 绑定被拒
	if _, status := s.BindReviewBot(admin, b.ID, "gitlab", "acme", "svc", 0); status != 200 {
		t.Fatalf("bot bind=%d", status)
	}
	if _, status := s.BindReviewWorkflow(admin, wf.ID, "gitlab", "acme", "svc", 0); status != 409 {
		t.Fatalf("workflow bind with bot binding status=%d", status)
	}
	if _, status := s.UnbindReviewBot(admin, b.ID, "gitlab", "acme", "svc"); status != 200 {
		t.Fatalf("bot unbind=%d", status)
	}
	if _, status := s.BindReviewWorkflow(admin, wf.ID, "gitlab", "acme", "svc", 5); status != 200 {
		t.Fatalf("workflow bind=%d", status)
	}
	// 反向互斥：已绑 workflow 的仓库拒绝 Bot 绑定
	if _, status := s.BindReviewBot(admin, b.ID, "gitlab", "acme", "svc", 0); status != 409 {
		t.Fatalf("bot bind with workflow binding status=%d", status)
	}
	// 同仓第二个 workflow 绑定被拒
	wf2 := mustCreateWorkflow(t, s, admin, workflowBody(t, "wf-bind-2", reviewflow.Step{ID: "a", Bot: "wf-bind-bot"}))
	if _, status := s.PublishReviewWorkflow(admin, wf2.ID, "v1"); status != 200 {
		t.Fatal(status)
	}
	if _, status := s.BindReviewWorkflow(admin, wf2.ID, "gitlab", "acme", "svc", 0); status != 409 {
		t.Fatalf("second workflow bind status=%d", status)
	}
	// 删除工作流 → 绑定级联停用
	if _, status := s.DeleteReviewWorkflow(admin, wf.ID); status != 200 {
		t.Fatalf("delete=%d", status)
	}
	if _, status := s.BindReviewWorkflow(admin, wf2.ID, "gitlab", "acme", "svc", 0); status != 200 {
		t.Fatalf("after deletion bind wf2=%d", status)
	}
}
