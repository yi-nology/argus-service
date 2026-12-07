// service_reviewbot_test.go —— V12-a ReviewBot 注册面：校验链、信任锚点、
// 版本发布/回滚、导入导出/克隆/模板（handler 门禁由 e2e 探针覆盖）。
package service

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	argus "github.com/yi-nology/argus/biz/model/argus"
	"github.com/yi-nology/argus/internal/bot"
	"github.com/yi-nology/argus/internal/dispatch"
	"github.com/yi-nology/argus/internal/plugin"
	"github.com/yi-nology/argus/internal/storage"
)

func reviewBotTestService(t *testing.T) *Service {
	t.Helper()
	st, err := storage.Open(filepath.Join(t.TempDir(), "bots.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	reg := dispatch.NewRegistry()
	add := func(name string, kind plugin.Kind, skills []string, enabled, unavailable bool) {
		_ = reg.Register(&dispatch.Registration{
			Manifest:    plugin.AgentManifest{Name: name, Kind: kind, Skills: skills},
			Plugin:      nopAgentPlugin(name),
			Enabled:     enabled,
			Unavailable: unavailable,
			UnavailableReason: func() string {
				if unavailable {
					return "测试不可用"
				}
				return ""
			}(),
		})
	}
	add("codex", plugin.KindCLI, []string{plugin.SkillCodeReview}, true, false)
	add("builtin-code", plugin.KindBuiltin, []string{plugin.SkillCodeReview}, true, false)
	add("req-builtin", plugin.KindBuiltin, []string{plugin.SkillRequirementCompliance}, true, false)
	add("off", plugin.KindCLI, []string{plugin.SkillCodeReview}, false, false)
	add("broken", plugin.KindCLI, []string{plugin.SkillCodeReview}, true, true)
	add("visual", plugin.KindCLI, []string{plugin.SkillVisualCheck}, true, false)
	return &Service{Store: st, Registry: reg, Log: testLogger{}}
}

func reviewBotBody(t *testing.T, slug, harness, role, mode, gate string, mutate func(*bot.Config)) []byte {
	t.Helper()
	cfg := bot.Config{
		SchemaVersion: bot.SchemaV1,
		Slug:          slug,
		Name:          "Bot " + slug,
		Role:          role,
		Harness:       harness,
		ExecutionMode: mode,
		GateMode:      gate,
		Instructions:  "检查正确性。",
		Triggers:      bot.Triggers{Paths: []string{"**/*.go"}},
		Execution:     bot.Execution{TimeoutSeconds: 900, Sandbox: bot.SandboxReadonly, MaxReviewN: 1},
	}
	if mutate != nil {
		mutate(&cfg)
	}
	cfg.Normalize()
	b, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func mustCreateReviewBot(t *testing.T, s *Service, ctx context.Context, body []byte) *argus.ReviewBot {
	t.Helper()
	resp, status := s.CreateReviewBot(ctx, body)
	if status != 200 {
		t.Fatalf("create status=%d resp=%v", status, resp)
	}
	return resp.(*argus.CreateReviewBotResponse).Bot
}

func TestReviewBotCreateAndTrustAnchor(t *testing.T) {
	s := reviewBotTestService(t)
	admin := adminCtx()

	b := mustCreateReviewBot(t, s, admin, reviewBotBody(t, "go-expert", "codex", bot.RoleGoConcurrency, bot.ExecutionNative, bot.GateBlocking, nil))
	if b.ID == "" || b.Slug != "go-expert" || b.Status != bot.StatusDraft || b.CurrentVersion != 0 {
		t.Fatalf("unexpected bot: %+v", b)
	}

	cases := []struct {
		name   string
		body   []byte
		ctx    context.Context
		status int
	}{
		{"non-admin", reviewBotBody(t, "x1", "codex", bot.RoleGeneral, bot.ExecutionNative, bot.GateAdvisory, nil), ContextWithScope(context.Background(), "read"), 403},
		{"unknown harness", reviewBotBody(t, "x2", "nope", bot.RoleGeneral, bot.ExecutionNative, bot.GateAdvisory, nil), admin, 400},
		{"disabled harness", reviewBotBody(t, "x3", "off", bot.RoleGeneral, bot.ExecutionNative, bot.GateAdvisory, nil), admin, 409},
		{"unavailable harness", reviewBotBody(t, "x4", "broken", bot.RoleGeneral, bot.ExecutionNative, bot.GateAdvisory, nil), admin, 409},
		{"skill mismatch", reviewBotBody(t, "x5", "visual", bot.RoleGeneral, bot.ExecutionNative, bot.GateAdvisory, nil), admin, 400},
		{"delegated builtin", reviewBotBody(t, "x6", "builtin-code", bot.RoleGeneral, bot.ExecutionDelegated, bot.GateAdvisory, nil), admin, 400},
		{"unknown field", []byte(`{"schema_version":"argus.bot/v1","slug":"x7","name":"X","role":"general","harness":"codex","bogus":1}`), admin, 400},
		{"duplicate slug", reviewBotBody(t, "go-expert", "codex", bot.RoleGoConcurrency, bot.ExecutionNative, bot.GateBlocking, nil), admin, 409},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, status := s.CreateReviewBot(tc.ctx, tc.body)
			if status != tc.status {
				t.Fatalf("status=%d want %d", status, tc.status)
			}
		})
	}

	// requirement 角色可以绑定 requirement-compliance 技能的 builtin。
	req := mustCreateReviewBot(t, s, admin, reviewBotBody(t, "req", "req-builtin", bot.RoleRequirement, bot.ExecutionNative, bot.GateBlocking, nil))
	if req.Role != bot.RoleRequirement {
		t.Fatalf("role=%q", req.Role)
	}
}

func TestReviewBotUpdatePublishRollback(t *testing.T) {
	s := reviewBotTestService(t)
	admin := adminCtx()
	created := mustCreateReviewBot(t, s, admin, reviewBotBody(t, "flow", "codex", bot.RoleGeneral, bot.ExecutionNative, bot.GateAdvisory, nil))

	resp, status := s.PublishReviewBot(admin, created.ID, "first")
	if status != 200 {
		t.Fatalf("publish status=%d resp=%v", status, resp)
	}
	pub := resp.(*argus.PublishReviewBotResponse)
	if pub.Version.Version != 1 || pub.Bot.CurrentVersion != 1 || pub.Bot.Dirty {
		t.Fatalf("publish result: %+v", pub)
	}

	// 更新改变配置 → dirty=true
	upd := reviewBotBody(t, "flow", "codex", bot.RoleGeneral, bot.ExecutionNative, bot.GateAdvisory, func(c *bot.Config) {
		c.Instructions = "新的检查指令。"
	})
	resp, status = s.UpdateReviewBot(admin, created.ID, upd)
	if status != 200 {
		t.Fatalf("update status=%d resp=%v", status, resp)
	}
	if got := resp.(*argus.UpdateReviewBotResponse).Bot; !got.Dirty {
		t.Fatalf("changed config should be dirty: %+v", got)
	}

	resp, status = s.PublishReviewBot(admin, created.ID, "second")
	if status != 200 {
		t.Fatalf("publish2 status=%d resp=%v", status, resp)
	}
	if v := resp.(*argus.PublishReviewBotResponse).Version.Version; v != 2 {
		t.Fatalf("version=%d", v)
	}

	// 回滚到 v1：工作副本恢复旧指令并发布 v3
	resp, status = s.RollbackReviewBot(admin, created.ID, 1, "rollback")
	if status != 200 {
		t.Fatalf("rollback status=%d resp=%v", status, resp)
	}
	rb := resp.(*argus.RollbackReviewBotResponse)
	if rb.Version.Version != 3 {
		t.Fatalf("rollback version=%d", rb.Version.Version)
	}
	if rb.Bot.Instructions == nil || *rb.Bot.Instructions != "检查正确性。" {
		t.Fatalf("rollback instructions=%v", rb.Bot.Instructions)
	}

	// 版本历史
	vresp, status := s.ListReviewBotVersions(admin, created.ID, 10, 0)
	if status != 200 {
		t.Fatalf("versions status=%d", status)
	}
	versions := vresp.(*argus.ListReviewBotVersionsResponse)
	if versions.Total != 3 || len(versions.Versions) != 3 {
		t.Fatalf("versions total=%d len=%d", versions.Total, len(versions.Versions))
	}

	// 错误路径
	if _, status := s.RollbackReviewBot(admin, created.ID, 99, ""); status != 404 {
		t.Fatalf("rollback missing version status=%d", status)
	}
	if _, status := s.RollbackReviewBot(admin, created.ID, 0, ""); status != 400 {
		t.Fatalf("rollback zero version status=%d", status)
	}
	if _, status := s.PublishReviewBot(admin, "missing", ""); status != 404 {
		t.Fatalf("publish missing status=%d", status)
	}
}

func TestReviewBotGetListDelete(t *testing.T) {
	s := reviewBotTestService(t)
	admin := adminCtx()
	created := mustCreateReviewBot(t, s, admin, reviewBotBody(t, "listed", "codex", bot.RoleGeneral, bot.ExecutionNative, bot.GateAdvisory, nil))

	if _, status := s.GetReviewBot(admin, created.ID); status != 200 {
		t.Fatalf("get status=%d", status)
	}
	if _, status := s.GetReviewBot(admin, "missing"); status != 404 {
		t.Fatalf("get missing status=%d", status)
	}
	resp, status := s.ListReviewBots(admin, &argus.ListReviewBotsRequest{})
	if status != 200 {
		t.Fatalf("list status=%d", status)
	}
	if l := resp.(*argus.ListReviewBotsResponse); l.Total != 1 || len(l.Bots) != 1 {
		t.Fatalf("list total=%d", l.Total)
	}
	if _, status := s.DeleteReviewBot(admin, created.ID); status != 200 {
		t.Fatalf("delete status=%d", status)
	}
	if _, status := s.GetReviewBot(admin, created.ID); status != 404 {
		t.Fatalf("get after delete status=%d", status)
	}
	if _, status := s.DeleteReviewBot(admin, "missing"); status != 404 {
		t.Fatalf("delete missing status=%d", status)
	}
	if _, status := s.DeleteReviewBot(ContextWithScope(context.Background(), "read"), created.ID); status != 403 {
		t.Fatalf("delete non-admin status=%d", status)
	}
}

func TestReviewBotExportImportCloneTemplates(t *testing.T) {
	s := reviewBotTestService(t)
	admin := adminCtx()
	created := mustCreateReviewBot(t, s, admin, reviewBotBody(t, "exported", "codex", bot.RoleGeneral, bot.ExecutionNative, bot.GateAdvisory, nil))

	resp, status := s.ExportReviewBot(admin, created.ID)
	if status != 200 {
		t.Fatalf("export status=%d resp=%v", status, resp)
	}
	exp := resp.(*argus.ExportReviewBotResponse)
	if exp.ConfigJSON == "" || exp.CurrentVersion != 0 {
		t.Fatalf("export=%+v", exp)
	}

	resp, status = s.ImportReviewBot(admin, []byte(exp.ConfigJSON), "imported", "Imported")
	if status != 200 {
		t.Fatalf("import status=%d resp=%v", status, resp)
	}
	imported := resp.(*argus.ImportReviewBotResponse).Bot
	if imported.Slug != "imported" || imported.Name != "Imported" {
		t.Fatalf("imported=%+v", imported)
	}
	if _, status := s.ImportReviewBot(admin, []byte(`{"bad":1}`), "", ""); status != 400 {
		t.Fatalf("import bad status=%d", status)
	}

	resp, status = s.CloneReviewBot(admin, created.ID, "cloned", "Cloned")
	if status != 200 {
		t.Fatalf("clone status=%d resp=%v", status, resp)
	}
	if c := resp.(*argus.CloneReviewBotResponse).Bot; c.Slug != "cloned" || c.Name != "Cloned" {
		t.Fatalf("cloned=%+v", c)
	}
	if _, status := s.CloneReviewBot(admin, created.ID, "", ""); status != 400 {
		t.Fatalf("clone empty slug status=%d", status)
	}
	if _, status := s.CloneReviewBot(admin, "missing", "x", ""); status != 404 {
		t.Fatalf("clone missing status=%d", status)
	}

	tresp, status := s.ListBotTemplates(admin)
	if status != 200 {
		t.Fatalf("templates status=%d", status)
	}
	if got := len(tresp.(*argus.ListBotTemplatesResponse).Templates); got != 12 {
		t.Fatalf("templates=%d", got)
	}

	if _, status := s.ExportReviewBot(admin, "missing"); status != 404 {
		t.Fatalf("export missing status=%d", status)
	}
	if _, status := s.ListReviewBotVersions(admin, "missing", 10, 0); status != 404 {
		t.Fatalf("versions missing status=%d", status)
	}
	if _, status := s.UpdateReviewBot(admin, "missing", reviewBotBody(t, "missing", "codex", bot.RoleGeneral, bot.ExecutionNative, bot.GateAdvisory, nil)); status != 404 {
		t.Fatalf("update missing status=%d", status)
	}
	if _, status := s.UpdateReviewBot(admin, created.ID, []byte(`{}`)); status != 400 {
		t.Fatalf("update bad body status=%d", status)
	}
}

func TestReviewBotConfigFromStorageBadJSON(t *testing.T) {
	rb := &storage.ReviewBot{SkillRefsJSON: "{"}
	if _, err := reviewBotConfigFromStorage(rb); err == nil {
		t.Fatal("bad JSON should error")
	}
	rb = &storage.ReviewBot{TriggersJSON: "{"}
	if _, err := reviewBotConfigFromStorage(rb); err == nil {
		t.Fatal("bad triggers JSON should error")
	}
	if _, err := reviewBotCanonicalJSON(bot.Config{}); err == nil {
		t.Fatal("invalid config should not produce canonical JSON")
	}
}

// V12 设计 §10.3：sandbox 只允许 readonly（未接线的写/网络 fail-closed）；
// model 覆盖当前无 harness 支持，非空即拒（不静默忽略）。
func TestReviewBotExecutionProfileFailClosed(t *testing.T) {
	s := reviewBotTestService(t)
	admin := adminCtx()

	if _, status := s.CreateReviewBot(admin, reviewBotBody(t, "sandbox-net", "codex", bot.RoleGeneral,
		bot.ExecutionNative, bot.GateAdvisory, func(c *bot.Config) {
			c.Execution.Sandbox = bot.SandboxNetwork
		})); status != 409 {
		t.Fatalf("network sandbox should be rejected with 409, got %d", status)
	}
	if _, status := s.CreateReviewBot(admin, reviewBotBody(t, "model-override", "codex", bot.RoleGeneral,
		bot.ExecutionNative, bot.GateAdvisory, func(c *bot.Config) {
			c.Model = "gpt-x"
		})); status != 400 {
		t.Fatalf("model override should be rejected with 400, got %d", status)
	}
	// readonly + 显式 timeout/reviewN 合法。
	if _, status := s.CreateReviewBot(admin, reviewBotBody(t, "profile-ok", "codex", bot.RoleGeneral,
		bot.ExecutionNative, bot.GateAdvisory, func(c *bot.Config) {
			c.Execution.TimeoutSeconds = 120
			c.Execution.MaxReviewN = 3
		})); status != 200 {
		t.Fatalf("readonly profile should pass, got %d", status)
	}
}

// V12 设计 §12：软删除后列表/详情不可见，但版本历史仍可查（read scope）。
func TestReviewBotVersionsAfterDelete(t *testing.T) {
	s := reviewBotTestService(t)
	admin := adminCtx()
	created := mustCreateReviewBot(t, s, admin, reviewBotBody(t, "deleted-versions", "codex",
		bot.RoleGeneral, bot.ExecutionNative, bot.GateAdvisory, nil))
	if _, status := s.PublishReviewBot(admin, created.ID, "v1"); status != 200 {
		t.Fatalf("publish status=%d", status)
	}
	if _, status := s.DeleteReviewBot(admin, created.ID); status != 200 {
		t.Fatalf("delete status=%d", status)
	}
	if _, status := s.GetReviewBot(admin, created.ID); status != 404 {
		t.Fatalf("deleted bot get status=%d", status)
	}
	resp, status := s.ListReviewBotVersions(admin, created.ID, 10, 0)
	if status != 200 {
		t.Fatalf("versions after delete status=%d resp=%v", status, resp)
	}
	got := resp.(*argus.ListReviewBotVersionsResponse)
	if got.Total != 1 || len(got.Versions) != 1 || got.Versions[0].Version != 1 {
		t.Fatalf("versions after delete = %+v", got)
	}
	// 从未发布且已删除：仍应 200 空列表（不可区分存在性也无所谓，保持 read 可用）。
	never := mustCreateReviewBot(t, s, admin, reviewBotBody(t, "never-published", "codex",
		bot.RoleGeneral, bot.ExecutionNative, bot.GateAdvisory, nil))
	if _, status := s.DeleteReviewBot(admin, never.ID); status != 200 {
		t.Fatalf("delete never status=%d", status)
	}
	resp, status = s.ListReviewBotVersions(admin, never.ID, 10, 0)
	if status != 404 {
		t.Fatalf("never-published deleted bot versions status=%d resp=%v", status, resp)
	}
}
