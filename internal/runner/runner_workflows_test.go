// runner_workflows_test.go —— V13-a 工作流绑定解析：步骤条件、串行依赖、
// Bot 绑定互斥、零命中显式空计划。
package runner

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/yi-nology/argus/internal/bot"
	"github.com/yi-nology/argus/internal/plugin"
	"github.com/yi-nology/argus/internal/reviewflow"
	"github.com/yi-nology/argus/internal/storage"
)

func publishRunnerWorkflow(t *testing.T, st *storage.Store, ctx context.Context, slug string, cfg reviewflow.Config) *storage.ReviewWorkflow {
	t.Helper()
	cfg.SchemaVersion = reviewflow.SchemaV1
	cfg.Slug = slug
	cfg.Normalize()
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	wf := storage.NewReviewWorkflow("tester")
	wf.Slug = slug
	wf.Name = cfg.Name
	wf.SchemaVersion = reviewflow.SchemaV1
	wf.ConfigJSON = string(raw)
	if err := st.CreateReviewWorkflow(ctx, wf); err != nil {
		t.Fatal(err)
	}
	if _, err := st.PublishReviewWorkflowVersion(ctx, wf.ID, 0, string(raw), "", "tester"); err != nil {
		t.Fatal(err)
	}
	return wf
}

func bindRunnerWorkflow(t *testing.T, st *storage.Store, ctx context.Context, workflowID, repo string) {
	t.Helper()
	if err := st.UpsertReviewWorkflowBinding(ctx, &storage.ReviewWorkflowBinding{
		WorkflowID: workflowID, Platform: "github", Owner: "acme", Repo: repo, Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}
}

func TestResolveReviewWorkflowPlan(t *testing.T) {
	r, st := botRunnerService(t)
	ctx := context.Background()
	_ = createRunnerBot(t, st, ctx, "wf-a", bot.ExecutionNative, bot.GateAdvisory)
	_ = createRunnerBot(t, st, ctx, "wf-b", bot.ExecutionNative, bot.GateAdvisory)
	wf := publishRunnerWorkflow(t, st, ctx, "wf-plan", reviewflow.Config{
		Name: "WF Plan",
		Steps: []reviewflow.Step{
			{ID: "base", Bot: "wf-a"},
			{ID: "cross", Bot: "wf-b", Mode: reviewflow.ModeCrossReview,
				Needs: []string{"base"}, InputFrom: []string{"base"}},
		},
	})
	bindRunnerWorkflow(t, st, ctx, wf.ID, "flow")

	pr := &plugin.PRContext{Platform: "github", Owner: "acme", Repo: "flow"}
	knobs, plan, err := r.resolveReviewBots(ctx, nil, pr, botTestDiff(), taskKnobs{})
	if err != nil || plan == nil || plan.WorkflowSlug != "wf-plan" {
		t.Fatalf("resolve: err=%v plan=%+v", err, plan)
	}
	if knobs.reviewExecution != "native" || len(plan.Orchestration) != 2 {
		t.Fatalf("knobs=%+v steps=%d", knobs, len(plan.Orchestration))
	}
	if plan.Orchestration[0].ID != "base" || plan.Orchestration[1].ID != "cross" ||
		plan.Orchestration[1].Mode != reviewflow.ModeCrossReview ||
		plan.Orchestration[1].BotVersion != 1 {
		t.Fatalf("steps=%+v", plan.Orchestration)
	}
	if !strings.Contains(plan.Summary, "workflow:wf-plan@v1") {
		t.Fatalf("summary=%q", plan.Summary)
	}
	if plan.Artifacts[plugin.ArtifactWorkflowSlug] != "wf-plan" {
		t.Fatalf("artifacts=%+v", plan.Artifacts)
	}
}

func TestResolveReviewWorkflowConditionsAndMutualExclusion(t *testing.T) {
	r, st := botRunnerService(t)
	ctx := context.Background()
	_ = createRunnerBot(t, st, ctx, "wf-c", bot.ExecutionNative, bot.GateAdvisory)
	wf := publishRunnerWorkflow(t, st, ctx, "wf-cond", reviewflow.Config{
		Name: "WF Cond",
		Steps: []reviewflow.Step{
			{ID: "go", Bot: "wf-c"},
			{ID: "py", Bot: "wf-c", When: reviewflow.When{Paths: []string{"**/*.py"}}},
		},
	})
	bindRunnerWorkflow(t, st, ctx, wf.ID, "cond")
	pr := &plugin.PRContext{Platform: "github", Owner: "acme", Repo: "cond"}
	_, plan, err := r.resolveReviewBots(ctx, nil, pr, botTestDiff(), taskKnobs{})
	if err != nil || plan == nil || len(plan.Orchestration) != 1 || plan.Orchestration[0].ID != "go" {
		t.Fatalf("condition filter: err=%v plan=%+v", err, plan)
	}

	// 全部步骤条件不命中 → 显式空计划（仍标记 WorkflowSlug，不回退旧选择面）
	wf2 := publishRunnerWorkflow(t, st, ctx, "wf-empty", reviewflow.Config{
		Name: "WF Empty",
		Steps: []reviewflow.Step{
			{ID: "py", Bot: "wf-c", When: reviewflow.When{Paths: []string{"**/*.py"}}},
		},
	})
	bindRunnerWorkflow(t, st, ctx, wf2.ID, "empty")
	prEmpty := &plugin.PRContext{Platform: "github", Owner: "acme", Repo: "empty"}
	_, plan, err = r.resolveReviewBots(ctx, nil, prEmpty, botTestDiff(), taskKnobs{})
	if err != nil || plan == nil || plan.WorkflowSlug != "wf-empty" || len(plan.Orchestration) != 0 {
		t.Fatalf("empty plan: err=%v plan=%+v", err, plan)
	}

	// 与 Bot 绑定互斥：同仓再绑 Bot → fail-closed
	rb := createRunnerBot(t, st, ctx, "wf-mix", bot.ExecutionNative, bot.GateAdvisory)
	bindRunnerBot(t, st, ctx, rb.ID, "empty")
	if _, _, err := r.resolveReviewBots(ctx, nil, prEmpty, botTestDiff(), taskKnobs{}); err == nil ||
		!strings.Contains(err.Error(), "互斥") {
		t.Fatalf("mixed binding should fail: %v", err)
	}
}

func TestResolveReviewWorkflowDryRunOverrideWins(t *testing.T) {
	r, st := botRunnerService(t)
	ctx := context.Background()
	rb := createRunnerBot(t, st, ctx, "wf-ov", bot.ExecutionNative, bot.GateAdvisory)
	wf := publishRunnerWorkflow(t, st, ctx, "wf-ov-flow", reviewflow.Config{
		Name:  "WF OV",
		Steps: []reviewflow.Step{{ID: "x", Bot: "wf-ov"}},
	})
	bindRunnerWorkflow(t, st, ctx, wf.ID, "ov")
	// bot_override 显式试跑：应跳过 workflow 绑定，走 dry-run Bot 路径。
	ov, _ := json.Marshal(map[string]any{"bot_id": rb.ID, "version": 1})
	arts, _ := json.Marshal(map[string]string{plugin.ArtifactBotOverride: string(ov)})
	task := &storage.Task{ArtifactsJSON: string(arts)}
	pr := &plugin.PRContext{Platform: "github", Owner: "acme", Repo: "ov"}
	_, plan, err := r.resolveReviewBots(ctx, task, pr, botTestDiff(), taskKnobs{})
	if err != nil || plan == nil || plan.WorkflowSlug != "" || len(plan.Selections) != 1 {
		t.Fatalf("override should win: err=%v plan=%+v", err, plan)
	}
}

func TestResolveReviewWorkflowDryRunWorkflowOverride(t *testing.T) {
	r, st := botRunnerService(t)
	ctx := context.Background()
	// Bot triggers 指向 .py（当前 diff 是 .go）：绑定路径会跳过，试跑应豁免。
	pyBot := createRunnerBotTriggers(t, st, ctx, "wf-py", bot.ExecutionNative, bot.GateAdvisory,
		`{"paths":["**/*.py"]}`, bot.Triggers{Paths: []string{"**/*.py"}})
	wf := publishRunnerWorkflow(t, st, ctx, "wf-dry", reviewflow.Config{
		Name: "WF Dry",
		Steps: []reviewflow.Step{
			{ID: "py", Bot: "wf-py"},
			{ID: "go-only", Bot: "wf-py", When: reviewflow.When{Paths: []string{"**/*.go"}}},
			{ID: "js-only", Bot: "wf-py", When: reviewflow.When{Paths: []string{"**/*.js"}}},
		},
	})
	// 仓上存在 Bot 绑定：显式 dry-run 覆盖应绕过互斥检查。
	bindRunnerBot(t, st, ctx, pyBot.ID, "dry")
	override, _ := json.Marshal(map[string]any{"workflow_id": wf.ID, "version": 1})
	arts, _ := json.Marshal(map[string]string{plugin.ArtifactWorkflowOverride: string(override)})
	task := &storage.Task{ArtifactsJSON: string(arts), DryRun: true}
	pr := &plugin.PRContext{Platform: "github", Owner: "acme", Repo: "dry"}
	_, plan, err := r.resolveReviewBots(ctx, task, pr, botTestDiff(), taskKnobs{})
	if err != nil || plan == nil || plan.WorkflowSlug != "wf-dry" {
		t.Fatalf("workflow override: err=%v plan=%+v", err, plan)
	}
	if len(plan.Orchestration) != 2 { // py（triggers 豁免）+ go-only；js-only 被 when 过滤
		t.Fatalf("steps=%+v", plan.Orchestration)
	}
	if plan.Orchestration[0].ID != "py" || plan.Orchestration[1].ID != "go-only" {
		t.Fatalf("steps order=%+v", plan.Orchestration)
	}
	if !strings.Contains(plan.Summary, "workflow:wf-dry@v1") || plan.WorkflowVer != 1 {
		t.Fatalf("summary=%q ver=%d", plan.Summary, plan.WorkflowVer)
	}

	// version 钉定历史快照：v2 后覆盖 v1 仍按 v1 执行。
	if _, err := st.PublishReviewWorkflowVersion(ctx, wf.ID, 1, wf.ConfigJSON, "", "tester"); err != nil {
		t.Fatal(err)
	}
	overrideV1, _ := json.Marshal(map[string]any{"workflow_id": wf.ID, "version": 1})
	arts, _ = json.Marshal(map[string]string{plugin.ArtifactWorkflowOverride: string(overrideV1)})
	task = &storage.Task{ArtifactsJSON: string(arts), DryRun: true}
	_, plan, err = r.resolveReviewBots(ctx, task, pr, botTestDiff(), taskKnobs{})
	if err != nil || plan.WorkflowVer != 1 || !strings.Contains(plan.Summary, "@v1") {
		t.Fatalf("pinned version: err=%v plan=%+v", err, plan)
	}

	// 未发布工作流不可试跑。
	draft := storage.NewReviewWorkflow("tester")
	draft.Slug = "wf-dry-draft"
	draft.Name = "Draft"
	draft.SchemaVersion = reviewflow.SchemaV1
	draft.ConfigJSON = wf.ConfigJSON
	if err := st.CreateReviewWorkflow(ctx, draft); err != nil {
		t.Fatal(err)
	}
	overrideDraft, _ := json.Marshal(map[string]any{"workflow_id": draft.ID, "version": 1})
	arts, _ = json.Marshal(map[string]string{plugin.ArtifactWorkflowOverride: string(overrideDraft)})
	task = &storage.Task{ArtifactsJSON: string(arts), DryRun: true}
	if _, _, err := r.resolveReviewBots(ctx, task, pr, botTestDiff(), taskKnobs{}); err == nil ||
		!strings.Contains(err.Error(), "未发布") {
		t.Fatalf("draft override should fail: %v", err)
	}

	// 非 dry-run 任务不得使用 workflow_override（防生产误注入）。
	nonDryArts, _ := json.Marshal(map[string]string{plugin.ArtifactWorkflowOverride: string(override)})
	task = &storage.Task{ArtifactsJSON: string(nonDryArts)}
	if _, _, err := r.resolveReviewBots(ctx, task, pr, botTestDiff(), taskKnobs{}); err == nil ||
		!strings.Contains(err.Error(), "dry-run") {
		t.Fatalf("non-dry-run override should fail: %v", err)
	}

	// 未知字段 / 版本不存在 / 尾随内容 → fail-closed。
	for _, raw := range []string{
		`{"workflow_id":"` + wf.ID + `","version":1,"extra":true}`,
		`{"workflow_id":"` + wf.ID + `","version":99}`,
		`{"workflow_id":"` + wf.ID + `","version":1} trailing`,
	} {
		arts, _ = json.Marshal(map[string]string{plugin.ArtifactWorkflowOverride: raw})
		task = &storage.Task{ArtifactsJSON: string(arts), DryRun: true}
		if _, _, err := r.resolveReviewBots(ctx, task, pr, botTestDiff(), taskKnobs{}); err == nil {
			t.Fatalf("bad override %s should fail", raw)
		}
	}
}
