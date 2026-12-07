// service_reviewbot_dryrun_test.go —— V12-c Bot 试跑：dry-run 任务创建与
// 零副作用标记（执行体仍是既有 Task.DryRun 链路）。
package service

import (
	"context"
	"strings"
	"testing"

	argus "github.com/yi-nology/argus/biz/model/argus"
	"github.com/yi-nology/argus/internal/bot"
	"github.com/yi-nology/argus/internal/config"
	"github.com/yi-nology/argus/internal/plugin"
)

func TestReviewBotDryRun(t *testing.T) {
	s := reviewBotTestService(t)
	s.Cfg = &config.Config{Platforms: map[string]config.PlatformConfig{
		"gitea": {BaseURL: "http://gitea.test", Token: "tok"},
	}}
	admin := adminCtx()
	created := mustCreateReviewBot(t, s, admin, reviewBotBody(t, "dry-bot", "codex", bot.RoleGeneral, bot.ExecutionNative, bot.GateAdvisory, nil))

	// 未发布不可试跑
	if _, status := s.DryRunReviewBot(admin, created.ID, "gitea", "acme", "svc", "1"); status != 409 {
		t.Fatalf("draft dry-run status=%d", status)
	}
	if _, status := s.PublishReviewBot(admin, created.ID, "v1"); status != 200 {
		t.Fatalf("publish status=%d", status)
	}
	resp, status := s.DryRunReviewBot(admin, created.ID, "gitea", "acme", "svc", "1")
	if status != 200 {
		t.Fatalf("dry-run status=%d resp=%v", status, resp)
	}
	out := resp.(*argus.DryRunReviewBotResponse)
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
	if !strings.Contains(task.ArtifactsJSON, plugin.ArtifactBotOverride) ||
		!strings.Contains(task.ArtifactsJSON, created.ID) {
		t.Fatalf("task artifacts missing bot override: %s", task.ArtifactsJSON)
	}

	// 权限/参数/不存在
	if _, status := s.DryRunReviewBot(ContextWithScope(context.Background(), "read"), created.ID, "gitea", "acme", "svc", "1"); status != 403 {
		t.Fatalf("non-admin status=%d", status)
	}
	if _, status := s.DryRunReviewBot(admin, created.ID, "", "acme", "svc", "1"); status != 400 {
		t.Fatalf("empty coords status=%d", status)
	}
	if _, status := s.DryRunReviewBot(admin, "missing", "gitea", "acme", "svc", "1"); status != 404 {
		t.Fatalf("missing bot status=%d", status)
	}
}
