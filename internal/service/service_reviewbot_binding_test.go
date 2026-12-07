// service_reviewbot_binding_test.go —— V12-b 绑定 API：发布门、幂等、解绑与权限。
package service

import (
	"context"
	"testing"

	argus "github.com/yi-nology/argus/biz/model/argus"
	"github.com/yi-nology/argus/internal/bot"
)

func TestReviewBotBindingAPI(t *testing.T) {
	s := reviewBotTestService(t)
	admin := adminCtx()
	created := mustCreateReviewBot(t, s, admin, reviewBotBody(t, "bind-me", "codex", bot.RoleGeneral, bot.ExecutionNative, bot.GateAdvisory, nil))

	// 草稿不可绑定
	if _, status := s.BindReviewBot(admin, created.ID, "github", "acme", "svc", 0); status != 409 {
		t.Fatalf("draft bind status=%d", status)
	}
	if _, status := s.PublishReviewBot(admin, created.ID, "v1"); status != 200 {
		t.Fatalf("publish status=%d", status)
	}
	resp, status := s.BindReviewBot(admin, created.ID, "github", "acme", "svc", 3)
	if status != 200 {
		t.Fatalf("bind status=%d resp=%v", status, resp)
	}
	if b := resp.(*argus.BindReviewBotResponse).Binding; b.Platform != "github" || b.Priority != 3 {
		t.Fatalf("binding=%+v", b)
	}
	// 幂等再绑更新 priority
	resp, status = s.BindReviewBot(admin, created.ID, "github", "acme", "svc", 9)
	if status != 200 || resp.(*argus.BindReviewBotResponse).Binding.Priority != 9 {
		t.Fatalf("rebind status=%d resp=%v", status, resp)
	}
	list, status := s.ListReviewBotBindings(admin, created.ID)
	if status != 200 {
		t.Fatalf("list status=%d", status)
	}
	if got := len(list.(*argus.ListReviewBotBindingsResponse).Bindings); got != 1 {
		t.Fatalf("bindings=%d", got)
	}
	// 参数与权限
	if _, status := s.BindReviewBot(admin, created.ID, "", "acme", "svc", 0); status != 400 {
		t.Fatalf("empty platform status=%d", status)
	}
	if _, status := s.BindReviewBot(ContextWithScope(context.Background(), "read"), created.ID, "github", "acme", "svc", 0); status != 403 {
		t.Fatalf("non-admin bind status=%d", status)
	}
	// triggers 全空 = 永不触发：发布允许（草稿态），绑定拒绝（避免静默空转）。
	noTrigger := mustCreateReviewBot(t, s, admin, reviewBotBody(t, "no-trigger", "codex",
		bot.RoleGeneral, bot.ExecutionNative, bot.GateAdvisory, func(c *bot.Config) {
			c.Triggers = bot.Triggers{}
		}))
	if _, status := s.PublishReviewBot(admin, noTrigger.ID, "v1"); status != 200 {
		t.Fatalf("empty-trigger publish status=%d", status)
	}
	if _, status := s.BindReviewBot(admin, noTrigger.ID, "github", "acme", "svc", 0); status != 409 {
		t.Fatalf("empty-trigger bind status=%d", status)
	}
	if _, status := s.UnbindReviewBot(ContextWithScope(context.Background(), "read"), created.ID, "github", "acme", "svc"); status != 403 {
		t.Fatalf("non-admin unbind status=%d", status)
	}
	// 解绑
	if _, status := s.UnbindReviewBot(admin, created.ID, "github", "acme", "svc"); status != 200 {
		t.Fatalf("unbind status=%d", status)
	}
	if _, status := s.UnbindReviewBot(admin, created.ID, "github", "acme", "svc"); status != 404 {
		t.Fatalf("second unbind status=%d", status)
	}
	if _, status := s.ListReviewBotBindings(admin, "missing"); status != 404 {
		t.Fatalf("list missing bot status=%d", status)
	}
}
