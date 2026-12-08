// service_reviewflow_dryrun_test.go —— V13-b Workflow 试跑：published-only、
// dry-run 零副作用标记、override artifact、kind 选择与权限/参数矩阵。
package service

import (
	"context"
	"strings"
	"testing"

	argus "github.com/yi-nology/argus/biz/model/argus"
	"github.com/yi-nology/argus/internal/bot"
	"github.com/yi-nology/argus/internal/config"
	"github.com/yi-nology/argus/internal/domain"
	"github.com/yi-nology/argus/internal/plugin"
	"github.com/yi-nology/argus/internal/reviewflow"
)

func TestReviewWorkflowDryRun(t *testing.T) {
	s := reviewBotTestService(t)
	s.Cfg = &config.Config{Platforms: map[string]config.PlatformConfig{
		"gitea": {BaseURL: "http://gitea.test", Token: "tok"},
	}}
	admin := adminCtx()
	rb := mustCreateReviewBot(t, s, admin, reviewBotBody(t, "dry-wf-bot", "codex", bot.RoleGeneral,
		bot.ExecutionNative, bot.GateAdvisory, nil))
	if _, status := s.PublishReviewBot(admin, rb.ID, "v1"); status != 200 {
		t.Fatalf("publish bot status=%d", status)
	}
	wf := mustCreateWorkflow(t, s, admin, workflowBody(t, "dry-wf",
		reviewflow.Step{ID: "a", Bot: "dry-wf-bot"},
		reviewflow.Step{ID: "b", Bot: "dry-wf-bot", Needs: []string{"a"}}))

	// 未发布不可试跑
	if _, status := s.DryRunReviewWorkflow(admin, wf.ID, "gitea", "acme", "svc", "1"); status != 409 {
		t.Fatalf("draft dry-run status=%d", status)
	}
	if _, status := s.PublishReviewWorkflow(admin, wf.ID, "v1"); status != 200 {
		t.Fatalf("publish workflow status=%d", status)
	}
	resp, status := s.DryRunReviewWorkflow(admin, wf.ID, "gitea", "acme", "svc", "1")
	if status != 200 {
		t.Fatalf("dry-run status=%d resp=%v", status, resp)
	}
	out := resp.(*argus.DryRunReviewWorkflowResponse)
	if out.TaskID == "" || !out.DryRun {
		t.Fatalf("dry-run resp=%+v", out)
	}
	task, err := s.Store.GetTask(context.Background(), out.TaskID)
	if err != nil {
		t.Fatalf("get task: %v", err)
	}
	if !task.DryRun {
		t.Fatal("task.DryRun should be true")
	}
	if !strings.Contains(task.ArtifactsJSON, plugin.ArtifactWorkflowOverride) ||
		!strings.Contains(task.ArtifactsJSON, wf.ID) {
		t.Fatalf("task artifacts missing workflow override: %s", task.ArtifactsJSON)
	}
	if task.Kind != domain.TaskKindCodeReview {
		t.Fatalf("kind=%s", task.Kind)
	}

	// requirement 角色工作流 → 合规任务
	reqBot := mustCreateReviewBot(t, s, admin, reviewBotBody(t, "dry-req-bot", "req-builtin",
		bot.RoleRequirement, bot.ExecutionNative, bot.GateAdvisory, nil))
	if _, status := s.PublishReviewBot(admin, reqBot.ID, "v1"); status != 200 {
		t.Fatalf("publish req bot status=%d", status)
	}
	wfReq := mustCreateWorkflow(t, s, admin, workflowBody(t, "dry-req",
		reviewflow.Step{ID: "req", Bot: "dry-req-bot"}))
	if _, status := s.PublishReviewWorkflow(admin, wfReq.ID, "v1"); status != 200 {
		t.Fatalf("publish req workflow status=%d", status)
	}
	resp, status = s.DryRunReviewWorkflow(admin, wfReq.ID, "gitea", "acme", "svc", "1")
	if status != 200 {
		t.Fatalf("req dry-run status=%d resp=%v", status, resp)
	}
	reqTask, err := s.Store.GetTask(context.Background(), resp.(*argus.DryRunReviewWorkflowResponse).TaskID)
	if err != nil {
		t.Fatalf("get req task: %v", err)
	}
	if reqTask.Kind != domain.TaskKindRequirementCompliance {
		t.Fatalf("req kind=%s", reqTask.Kind)
	}

	// 同 PR 在飞任务：不返回既有普通任务冒充试跑结果
	first, st := s.CreateTaskDirect(admin, domain.TaskKindCodeReview, "gitea", "acme", "busy", "1", nil, true)
	if st != 200 {
		t.Fatalf("seed in-flight task status=%d resp=%v", st, first)
	}
	if _, status := s.DryRunReviewWorkflow(admin, wf.ID, "gitea", "acme", "busy", "1"); status != 409 {
		t.Fatalf("in-flight dry-run status=%d", status)
	}

	// 权限/参数/不存在
	if _, status := s.DryRunReviewWorkflow(ContextWithScope(context.Background(), "read"),
		wf.ID, "gitea", "acme", "svc", "1"); status != 403 {
		t.Fatalf("non-admin status=%d", status)
	}
	if _, status := s.DryRunReviewWorkflow(admin, wf.ID, "", "acme", "svc", "1"); status != 400 {
		t.Fatalf("empty coords status=%d", status)
	}
	if _, status := s.DryRunReviewWorkflow(admin, "missing", "gitea", "acme", "svc", "1"); status != 404 {
		t.Fatalf("missing workflow status=%d", status)
	}
}
