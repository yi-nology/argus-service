// runner_bots_test.go —— V12-b 绑定解析：native 选择集、delegated 路由、
// 混绑/未发布 fail-closed、无绑定回退。
package runner

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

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

func botRunnerService(t testing.TB) (*Runner, *storage.Store) {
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

func createRunnerBot(t testing.TB, st *storage.Store, ctx context.Context, slug, mode, gate string) *storage.ReviewBot {
	t.Helper()
	return createRunnerBotTriggers(t, st, ctx, slug, mode, gate,
		`{"paths":["**/*.go"]}`, bot.Triggers{Paths: []string{"**/*.go"}})
}

func createRunnerBotTriggers(t testing.TB, st *storage.Store, ctx context.Context,
	slug, mode, gate, triggersJSON string, trig bot.Triggers) *storage.ReviewBot {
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
	rb.TriggersJSON = triggersJSON
	rb.ExecutionJSON = `{"timeout_seconds":120,"sandbox":"readonly","max_review_n":2}`
	if err := st.CreateReviewBot(ctx, rb); err != nil {
		t.Fatal(err)
	}
	cfg := bot.Config{
		SchemaVersion: bot.SchemaV1, Slug: slug, Name: slug, Role: bot.RoleGeneral,
		Harness: "correctness", ExecutionMode: mode, GateMode: gate, Instructions: rb.Instructions,
		Triggers:  trig,
		Execution: bot.Execution{TimeoutSeconds: 120, Sandbox: bot.SandboxReadonly, MaxReviewN: 2},
	}
	raw, _ := json.Marshal(cfg)
	if _, err := st.PublishReviewBotVersion(ctx, rb.ID, 0, string(raw), "", "tester"); err != nil {
		t.Fatal(err)
	}
	return rb
}

func botTestDiff() *plugin.DiffContext {
	return &plugin.DiffContext{Files: []plugin.DiffFile{{Path: "a.go"}}}
}

func bindRunnerBot(t testing.TB, st *storage.Store, ctx context.Context, botID, repo string) {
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
	if _, plan, err := r.resolveReviewBots(ctx, nil, pr, botTestDiff(), taskKnobs{}); err != nil || plan != nil {
		t.Fatalf("no-binding should return nil plan: %v %+v", err, plan)
	}

	// native advisory
	rb := createRunnerBot(t, st, ctx, "adv-bot", bot.ExecutionNative, bot.GateAdvisory)
	bindRunnerBot(t, st, ctx, rb.ID, "native")
	knobs, plan, err := r.resolveReviewBots(ctx, nil, pr, botTestDiff(), taskKnobs{})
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
	// 执行画像：Bot 的 timeout/max_review_n 必须落到 Selection manifest 副本。
	if sel.Reg.Manifest.Timeout != 120*time.Second || sel.Reg.Manifest.ReviewN != 2 {
		t.Fatalf("execution profile not applied: timeout=%v reviewN=%d",
			sel.Reg.Manifest.Timeout, sel.Reg.Manifest.ReviewN)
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
		&plugin.PRContext{Platform: "github", Owner: "acme", Repo: "no-binding"}, nil, taskKnobs{})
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
	knobs, plan, err = r.resolveReviewBots(ctx, nil, prD, botTestDiff(), taskKnobs{})
	if err != nil || plan == nil || !plan.Delegated {
		t.Fatalf("delegated resolve: err=%v plan=%+v", err, plan)
	}
	if knobs.reviewExecution != "delegated" || knobs.reviewHarness != "correctness" {
		t.Fatalf("delegated knobs=%+v", knobs)
	}
	if plan.Artifacts[plugin.ArtifactBotSlug] != "del-bot" || plan.Artifacts[plugin.ArtifactBotInstructions] == "" {
		t.Fatalf("delegated artifacts=%+v", plan.Artifacts)
	}
	if plan.Artifacts[plugin.ArtifactBotTimeoutSeconds] != "120" || plan.Artifacts[plugin.ArtifactBotReviewN] != "2" {
		t.Fatalf("delegated execution profile artifacts=%+v", plan.Artifacts)
	}
}

func TestResolveReviewBotsTriggers(t *testing.T) {
	r, st := botRunnerService(t)
	ctx := context.Background()

	// 不命中：py-only Bot 绑到 Go 改动 → 显式空选择集（不得回退 SelectCtx）。
	rbPy := createRunnerBotTriggers(t, st, ctx, "py-only", bot.ExecutionNative, bot.GateAdvisory,
		`{"paths":["**/*.py"]}`, bot.Triggers{Paths: []string{"**/*.py"}})
	bindRunnerBot(t, st, ctx, rbPy.ID, "trigger-miss")
	pr := &plugin.PRContext{Platform: "github", Owner: "acme", Repo: "trigger-miss"}
	knobs, plan, err := r.resolveReviewBots(ctx, nil, pr, botTestDiff(), taskKnobs{})
	if err != nil || plan == nil || !plan.Explicit || len(plan.Selections) != 0 {
		t.Fatalf("miss should be explicit empty plan: err=%v plan=%+v", err, plan)
	}
	if knobs.reviewExecution != "native" || knobs.reviewHarness != "" {
		t.Fatalf("miss knobs=%+v", knobs)
	}
	if !strings.Contains(plan.Summary, "跳过") {
		t.Fatalf("miss summary=%q", plan.Summary)
	}

	// 全空 triggers = 永不触发（V12 设计 §11.1）。
	rbEmpty := createRunnerBotTriggers(t, st, ctx, "empty-trigger", bot.ExecutionNative, bot.GateAdvisory,
		`{}`, bot.Triggers{})
	bindRunnerBot(t, st, ctx, rbEmpty.ID, "trigger-empty")
	if _, plan, err := r.resolveReviewBots(ctx, nil,
		&plugin.PRContext{Platform: "github", Owner: "acme", Repo: "trigger-empty"}, botTestDiff(), taskKnobs{}); err != nil || plan == nil || !plan.Explicit || len(plan.Selections) != 0 {
		t.Fatalf("empty triggers should never fire: err=%v plan=%+v", err, plan)
	}

	// 类型间 OR：paths 不中但 labels 命中 → 参与。
	rbLabel := createRunnerBotTriggers(t, st, ctx, "label-bot", bot.ExecutionNative, bot.GateAdvisory,
		`{"paths":["**/*.py"],"labels":["deep-review"]}`,
		bot.Triggers{Paths: []string{"**/*.py"}, Labels: []string{"deep-review"}})
	bindRunnerBot(t, st, ctx, rbLabel.ID, "trigger-label")
	prLabel := &plugin.PRContext{Platform: "github", Owner: "acme", Repo: "trigger-label",
		Labels: []string{"deep-review"}}
	_, plan, err = r.resolveReviewBots(ctx, nil, prLabel, botTestDiff(), taskKnobs{})
	if err != nil || plan == nil || len(plan.Selections) != 1 ||
		plan.Selections[0].Reg.Manifest.Name != "bot:label-bot" {
		t.Fatalf("label trigger should fire: err=%v plan=%+v", err, plan)
	}

	// events 命中；eventType 为空（手动任务）按命中处理。
	rbEvent := createRunnerBotTriggers(t, st, ctx, "event-bot", bot.ExecutionNative, bot.GateAdvisory,
		`{"events":["cr.opened"]}`, bot.Triggers{Events: []string{"cr.opened"}})
	bindRunnerBot(t, st, ctx, rbEvent.ID, "trigger-event")
	prEvent := &plugin.PRContext{Platform: "github", Owner: "acme", Repo: "trigger-event",
		EventType: "cr.opened"}
	_, plan, err = r.resolveReviewBots(ctx, nil, prEvent, botTestDiff(), taskKnobs{})
	if err != nil || plan == nil || len(plan.Selections) != 1 ||
		plan.Selections[0].Reg.Manifest.Name != "bot:event-bot" {
		t.Fatalf("event trigger should fire: err=%v plan=%+v", err, plan)
	}
	prEvent.EventType = "cr.synchronize"
	if _, plan, err := r.resolveReviewBots(ctx, nil, prEvent, botTestDiff(), taskKnobs{}); err != nil || plan == nil || !plan.Explicit {
		t.Fatalf("unmatched event should be explicit empty: err=%v plan=%+v", err, plan)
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
	if _, _, err := r.resolveReviewBots(ctx, nil, &plugin.PRContext{Platform: "github", Owner: "acme", Repo: "mixed"}, botTestDiff(), taskKnobs{}); err == nil || !strings.Contains(err.Error(), "混绑") {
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
	if _, _, err := r.resolveReviewBots(ctx, nil, &plugin.PRContext{Platform: "github", Owner: "acme", Repo: "draft"}, botTestDiff(), taskKnobs{}); err == nil || !strings.Contains(err.Error(), "未发布") {
		t.Fatalf("draft should fail closed: %v", err)
	}
}

// 覆盖层快照：一个任务的 N 个绑定 Bot 只读一次 plugin_overrides，
// 且同任务内所有选择看到一致生效值（O(N) → O(1) DB 读）。
func TestResolveReviewBotsSingleOverridesRead(t *testing.T) {
	r, st := botRunnerService(t)
	ctx := context.Background()
	reads := 0
	r.Dispatcher.WithEnabledOverrides(func(context.Context) map[string]bool {
		reads++
		return nil // nil = 读失败降级/无覆盖，按装配值
	})
	repo := "snapshot"
	for _, slug := range []string{"snap-a", "snap-b"} {
		rb := createRunnerBot(t, st, ctx, slug, bot.ExecutionNative, bot.GateAdvisory)
		bindRunnerBot(t, st, ctx, rb.ID, repo)
	}
	_, plan, err := r.resolveReviewBots(ctx, nil,
		&plugin.PRContext{Platform: "github", Owner: "acme", Repo: repo}, botTestDiff(), taskKnobs{})
	if err != nil || plan == nil || len(plan.Selections) != 2 {
		t.Fatalf("resolve: err=%v plan=%+v", err, plan)
	}
	if reads != 1 {
		t.Fatalf("overrides provider reads=%d, want 1（整任务快照）", reads)
	}
}

// 发布版本配置缓存：key=botID@version；命中后不再解析 JSON/读快照。
func TestReviewBotConfigCache(t *testing.T) {
	r, st := botRunnerService(t)
	ctx := context.Background()
	rb := createRunnerBot(t, st, ctx, "cached-bot", bot.ExecutionNative, bot.GateAdvisory)
	if _, err := r.loadReviewBotItem(ctx, rb.ID, 0); err != nil {
		t.Fatal(err)
	}
	cfg, ok := r.botCfgCache.get(rb.ID + "@1")
	if !ok || cfg.Slug != "cached-bot" {
		t.Fatalf("cache miss after load: ok=%v cfg=%+v", ok, cfg)
	}
	// 新版本 → 新 key（旧条目不影响）；不存在的版本仍 fail-closed。
	if _, err := r.loadReviewBotItem(ctx, rb.ID, 99); err == nil {
		t.Fatal("missing version should error")
	}
	if _, ok := r.botCfgCache.get(rb.ID + "@99"); ok {
		t.Fatal("failed load must not populate cache")
	}
}

// BenchmarkLoadReviewBotItem 冷/热缓存对照：热路径省一次 DB 快照读 + JSON 解析。
func BenchmarkLoadReviewBotItem(b *testing.B) {
	r, st := botRunnerService(b)
	ctx := context.Background()
	rb := createRunnerBot(b, st, ctx, "bench-bot", bot.ExecutionNative, bot.GateAdvisory)
	b.Run("warm-cache", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if _, err := r.loadReviewBotItem(ctx, rb.ID, 0); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("cold-cache", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			r.botCfgCache = runnerBotCfgCache{}
			if _, err := r.loadReviewBotItem(ctx, rb.ID, 0); err != nil {
				b.Fatal(err)
			}
		}
	})
}

// 无绑定仓库不得为覆盖层快照付 DB 读（回归：env 创建必须在有候选 Bot 之后）。
func TestResolveReviewBotsNoBindingSkipsOverridesRead(t *testing.T) {
	r, _ := botRunnerService(t)
	ctx := context.Background()
	reads := 0
	r.Dispatcher.WithEnabledOverrides(func(context.Context) map[string]bool {
		reads++
		return nil
	})
	_, plan, err := r.resolveReviewBots(ctx, nil,
		&plugin.PRContext{Platform: "github", Owner: "acme", Repo: "no-bots"}, botTestDiff(), taskKnobs{})
	if err != nil || plan != nil {
		t.Fatalf("no-binding should return nil plan: err=%v plan=%+v", err, plan)
	}
	if reads != 0 {
		t.Fatalf("overrides provider reads=%d, want 0（无绑定仓库不应读覆盖层）", reads)
	}
}
