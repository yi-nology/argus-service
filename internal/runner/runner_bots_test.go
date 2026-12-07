// runner_bots_test.go —— V12-b 绑定解析：native 选择集、delegated 路由、
// 混绑/未发布 fail-closed、无绑定回退。
package runner

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/oekit/logx"

	"github.com/yi-nology/argus/internal/bot"
	"github.com/yi-nology/argus/internal/dispatch"
	"github.com/yi-nology/argus/internal/domain"
	"github.com/yi-nology/argus/internal/plugin"
	"github.com/yi-nology/argus/internal/storage"
)

type botRunnerPlugin struct{}

func (botRunnerPlugin) Manifest() plugin.AgentManifest {
	return plugin.AgentManifest{Name: "correctness", Kind: plugin.KindBuiltin, Skills: []string{plugin.SkillCodeReview}}
}

func (botRunnerPlugin) Invoke(context.Context, plugin.Task) (plugin.Result, error) {
	return plugin.Result{Findings: []domain.Finding{
		{File: "a.go", Line: 1, Severity: plugin.SeverityHigh, Comment: "问题"},
	}}, nil
}

func botRunnerService(t *testing.T) (*Runner, *storage.Store) {
	t.Helper()
	st, err := storage.Open(filepath.Join(t.TempDir(), "runner-bots.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	reg := dispatch.NewRegistry()
	if err := reg.Register(&dispatch.Registration{
		Manifest: plugin.AgentManifest{Name: "correctness", Kind: plugin.KindBuiltin, Skills: []string{plugin.SkillCodeReview}},
		Plugin:   botRunnerPlugin{}, Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}
	return &Runner{Store: st, Dispatcher: dispatch.NewDispatcher(reg, logx.NewSlogLogger("test"))}, st
}

func createRunnerBot(t *testing.T, st *storage.Store, ctx context.Context, slug, mode, gate string) *storage.ReviewBot {
	t.Helper()
	rb := storage.NewReviewBot("tester")
	rb.Slug = slug
	rb.Name = slug
	rb.Role = bot.RoleGeneral
	rb.Harness = "correctness"
	rb.ExecutionMode = mode
	rb.GateMode = gate
	rb.Instructions = "检查正确性。"
	rb.SchemaVersion = bot.SchemaV1
	rb.SkillRefsJSON = "[]"
	rb.TriggersJSON = "{}"
	rb.ExecutionJSON = `{"timeout_seconds":900,"sandbox":"readonly","max_review_n":1}`
	if err := st.CreateReviewBot(ctx, rb); err != nil {
		t.Fatal(err)
	}
	cfg := bot.Config{
		SchemaVersion: bot.SchemaV1, Slug: slug, Name: slug, Role: bot.RoleGeneral,
		Harness: "correctness", ExecutionMode: mode, GateMode: gate, Instructions: rb.Instructions,
	}
	raw, _ := json.Marshal(cfg)
	if _, err := st.PublishReviewBotVersion(ctx, rb.ID, 0, string(raw), "", "tester"); err != nil {
		t.Fatal(err)
	}
	return rb
}

func bindRunnerBot(t *testing.T, st *storage.Store, ctx context.Context, botID, repo string) {
	t.Helper()
	if err := st.UpsertReviewBotBinding(ctx, &storage.ReviewBotBinding{
		BotID: botID, Platform: "github", Owner: "acme", Repo: repo, Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}
}

func TestResolveReviewBotsNativeAndDelegated(t *testing.T) {
	r, st := botRunnerService(t)
	ctx := context.Background()
	pr := &plugin.PRContext{Platform: "github", Owner: "acme", Repo: "native"}

	// 无绑定 → 回退
	if _, plan, err := r.resolveReviewBots(ctx, nil, pr, taskKnobs{}); err != nil || plan != nil {
		t.Fatalf("no-binding should return nil plan: %v %+v", err, plan)
	}

	// native advisory
	rb := createRunnerBot(t, st, ctx, "adv-bot", bot.ExecutionNative, bot.GateAdvisory)
	bindRunnerBot(t, st, ctx, rb.ID, "native")
	knobs, plan, err := r.resolveReviewBots(ctx, nil, pr, taskKnobs{})
	if err != nil || plan == nil || len(plan.Selections) != 1 {
		t.Fatalf("native resolve: err=%v plan=%+v", err, plan)
	}
	if knobs.reviewExecution != "native" || knobs.reviewHarness != "" {
		t.Fatalf("knobs=%+v", knobs)
	}
	if !strings.Contains(plan.Summary, "adv-bot@v1") {
		t.Fatalf("summary=%q", plan.Summary)
	}
	sel := plan.Selections[0]
	if sel.Reg.Manifest.Name != "bot:adv-bot" {
		t.Fatalf("manifest=%+v", sel.Reg.Manifest)
	}
	res, err := sel.Reg.Plugin.Invoke(ctx, plugin.Task{})
	if err != nil || len(res.Findings) != 1 || !res.Findings[0].Advisory || res.Findings[0].By != "bot:adv-bot" {
		t.Fatalf("invoke: %+v %v", res.Findings, err)
	}

	// dry-run override：无绑定仓库也能只跑指定 Bot（V12-c）
	ov, _ := json.Marshal(map[string]any{"bot_id": rb.ID, "version": 1})
	artJSON, _ := json.Marshal(map[string]string{plugin.ArtifactBotOverride: string(ov)})
	overrideTask := &storage.Task{ArtifactsJSON: string(artJSON)}
	knobs, plan, err = r.resolveReviewBots(ctx, overrideTask,
		&plugin.PRContext{Platform: "github", Owner: "acme", Repo: "no-binding"}, taskKnobs{})
	if err != nil || plan == nil || len(plan.Selections) != 1 {
		t.Fatalf("override resolve: err=%v plan=%+v", err, plan)
	}
	if plan.Selections[0].Reg.Manifest.Name != "bot:adv-bot" {
		t.Fatalf("override manifest=%+v", plan.Selections[0].Reg.Manifest)
	}
	if knobs.reviewExecution != "native" {
		t.Fatalf("override knobs=%+v", knobs)
	}

	// delegated
	rbD := createRunnerBot(t, st, ctx, "del-bot", bot.ExecutionDelegated, bot.GateBlocking)
	bindRunnerBot(t, st, ctx, rbD.ID, "delegated")
	prD := &plugin.PRContext{Platform: "github", Owner: "acme", Repo: "delegated"}
	knobs, plan, err = r.resolveReviewBots(ctx, nil, prD, taskKnobs{})
	if err != nil || plan == nil || !plan.Delegated {
		t.Fatalf("delegated resolve: err=%v plan=%+v", err, plan)
	}
	if knobs.reviewExecution != "delegated" || knobs.reviewHarness != "correctness" {
		t.Fatalf("delegated knobs=%+v", knobs)
	}
	if plan.Artifacts[plugin.ArtifactBotSlug] != "del-bot" || plan.Artifacts[plugin.ArtifactBotInstructions] == "" {
		t.Fatalf("delegated artifacts=%+v", plan.Artifacts)
	}
}

func TestResolveReviewBotsFailClosed(t *testing.T) {
	r, st := botRunnerService(t)
	ctx := context.Background()
	// native + delegated 混绑
	rbN := createRunnerBot(t, st, ctx, "mix-native", bot.ExecutionNative, bot.GateAdvisory)
	rbD := createRunnerBot(t, st, ctx, "mix-delegated", bot.ExecutionDelegated, bot.GateBlocking)
	bindRunnerBot(t, st, ctx, rbN.ID, "mixed")
	bindRunnerBot(t, st, ctx, rbD.ID, "mixed")
	if _, _, err := r.resolveReviewBots(ctx, nil, &plugin.PRContext{Platform: "github", Owner: "acme", Repo: "mixed"}, taskKnobs{}); err == nil || !strings.Contains(err.Error(), "混绑") {
		t.Fatalf("mixed should fail closed: %v", err)
	}

	// 草稿（未发布）Bot 被绑定 → 失败
	draft := storage.NewReviewBot("tester")
	draft.Slug = "draft-bot"
	draft.Name = "draft"
	draft.Role = bot.RoleGeneral
	draft.Harness = "correctness"
	draft.SchemaVersion = bot.SchemaV1
	if err := st.CreateReviewBot(ctx, draft); err != nil {
		t.Fatal(err)
	}
	bindRunnerBot(t, st, ctx, draft.ID, "draft")
	if _, _, err := r.resolveReviewBots(ctx, nil, &plugin.PRContext{Platform: "github", Owner: "acme", Repo: "draft"}, taskKnobs{}); err == nil || !strings.Contains(err.Error(), "未发布") {
		t.Fatalf("draft should fail closed: %v", err)
	}
}
