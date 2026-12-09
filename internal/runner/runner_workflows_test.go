// runner_workflows_test.go —— V13-a 工作流绑定解析：步骤条件、串行依赖、
// Bot 绑定互斥、零命中显式空计划。
package runner

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/yi-nology/argus/internal/bot"
	"github.com/yi-nology/argus/internal/domain"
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
	if err != nil || plan == nil || len(plan.Orchestration) != 2 {
		t.Fatalf("condition plan: err=%v plan=%+v", err, plan)
	}
	if plan.Orchestration[0].ID != "go" || plan.Orchestration[0].Skipped {
		t.Fatalf("go 步骤应参与：%+v", plan.Orchestration[0])
	}
	if plan.Orchestration[1].ID != "py" || !plan.Orchestration[1].Skipped ||
		!strings.Contains(plan.Orchestration[1].SkipReason, "when") {
		t.Fatalf("py 步骤应保留为显式 skipped 节点：%+v", plan.Orchestration[1])
	}
	if !strings.Contains(plan.Summary, "跳过 py") {
		t.Fatalf("摘要应透出跳过原因：%q", plan.Summary)
	}

	// 全部步骤条件不命中 → 仍保留 skipped 计划（不再删成空计划），
	// 显式标记 WorkflowSlug，不回退旧选择面。
	wf2 := publishRunnerWorkflow(t, st, ctx, "wf-empty", reviewflow.Config{
		Name: "WF Empty",
		Steps: []reviewflow.Step{
			{ID: "py", Bot: "wf-c", When: reviewflow.When{Paths: []string{"**/*.py"}}},
		},
	})
	bindRunnerWorkflow(t, st, ctx, wf2.ID, "empty")
	prEmpty := &plugin.PRContext{Platform: "github", Owner: "acme", Repo: "empty"}
	_, plan, err = r.resolveReviewBots(ctx, nil, prEmpty, botTestDiff(), taskKnobs{})
	if err != nil || plan == nil || plan.WorkflowSlug != "wf-empty" ||
		len(plan.Orchestration) != 1 || !plan.Orchestration[0].Skipped {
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

// 条件跳过的上游仍保留依赖边：下游 needs/input_from 不被静默删除。
func TestResolveReviewWorkflowKeepsRequiredDependency(t *testing.T) {
	r, st := botRunnerService(t)
	ctx := context.Background()
	_ = createRunnerBot(t, st, ctx, "dep-a", bot.ExecutionNative, bot.GateAdvisory)
	wf := publishRunnerWorkflow(t, st, ctx, "wf-dep", reviewflow.Config{
		Name: "WF Dep",
		Steps: []reviewflow.Step{
			{ID: "base", Bot: "dep-a", When: reviewflow.When{Paths: []string{"**/*.py"}}},
			{ID: "cross", Bot: "dep-a", Mode: reviewflow.ModeCrossReview,
				Needs: []string{"base"}, InputFrom: []string{"base"}},
		},
	})
	bindRunnerWorkflow(t, st, ctx, wf.ID, "dep")
	pr := &plugin.PRContext{Platform: "github", Owner: "acme", Repo: "dep"}
	_, plan, err := r.resolveReviewBots(ctx, nil, pr, botTestDiff(), taskKnobs{})
	if err != nil || plan == nil || len(plan.Orchestration) != 2 {
		t.Fatalf("resolve: err=%v plan=%+v", err, plan)
	}
	base, cross := plan.Orchestration[0], plan.Orchestration[1]
	if !base.Skipped {
		t.Fatalf("base 应因 when 未命中而跳过：%+v", base)
	}
	if len(cross.Needs) != 1 || cross.Needs[0] != "base" ||
		len(cross.InputFrom) != 1 || cross.InputFrom[0] != "base" {
		t.Fatalf("下游依赖边不得被删除：%+v", cross)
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
	if len(plan.Orchestration) != 3 { // py（triggers 豁免）+ go-only；js-only 保留为显式 skipped
		t.Fatalf("steps=%+v", plan.Orchestration)
	}
	if plan.Orchestration[0].ID != "py" || plan.Orchestration[1].ID != "go-only" {
		t.Fatalf("steps order=%+v", plan.Orchestration)
	}
	if !plan.Orchestration[2].Skipped || plan.Orchestration[2].ID != "js-only" {
		t.Fatalf("js-only 应保留为 skipped 节点：%+v", plan.Orchestration[2])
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

// V13-c：delegated Bot 可作为工作流步骤；步骤预算与委派标记进计划与快照。
func TestResolveReviewWorkflowDelegatedStepAndBudget(t *testing.T) {
	r, st := botRunnerService(t)
	ctx := context.Background()
	createRunnerBot(t, st, ctx, "wf-del", bot.ExecutionDelegated, bot.GateAdvisory)
	createRunnerBot(t, st, ctx, "wf-native", bot.ExecutionNative, bot.GateAdvisory)
	wf := publishRunnerWorkflow(t, st, ctx, "wf-v13c", reviewflow.Config{
		Name: "WF V13c",
		Steps: []reviewflow.Step{
			{ID: "del", Bot: "wf-del"},
			{ID: "nat", Bot: "wf-native", Needs: []string{"del"}},
		},
		Limits: reviewflow.Limits{MaxParallel: 2, MaxTokensPerStep: 5000},
	})
	bindRunnerWorkflow(t, st, ctx, wf.ID, "v13c")
	task := storage.NewTask(domain.TaskKindCodeReview, "github", "acme", "v13c", "1")
	task.HeadSHA = "sha-1"
	if err := st.CreateTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	pr := &plugin.PRContext{Platform: "github", Owner: "acme", Repo: "v13c", HeadSHA: "sha-1"}
	_, plan, err := r.resolveReviewBots(ctx, task, pr, botTestDiff(), taskKnobs{})
	if err != nil || plan == nil || len(plan.Orchestration) != 2 {
		t.Fatalf("resolve: err=%v plan=%+v", err, plan)
	}
	if !plan.Orchestration[0].Delegated || plan.Orchestration[1].Delegated {
		t.Fatalf("delegated 标记失真：%+v", plan.Orchestration)
	}
	if plan.StepTokenBudget != 5000 {
		t.Fatalf("步骤预算未注入：%d", plan.StepTokenBudget)
	}
	if !strings.Contains(plan.Summary, "/delegated") {
		t.Fatalf("摘要应标注 delegated：%q", plan.Summary)
	}

	// 快照重放保留委派标记与步骤预算。
	task2, err := st.GetTask(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	_, plan2, err := r.resolveReviewBots(ctx, task2, pr, botTestDiff(), taskKnobs{})
	if err != nil || plan2 == nil {
		t.Fatalf("replay: err=%v", err)
	}
	if !plan2.Orchestration[0].Delegated || plan2.StepTokenBudget != 5000 {
		t.Fatalf("快照应保留 delegated/预算：%+v budget=%d", plan2.Orchestration, plan2.StepTokenBudget)
	}
}

// V13-c：min_impact_risk 风险路由——低于下限跳过，未知风险 fail-open。
func TestResolveReviewWorkflowImpactRiskRouting(t *testing.T) {
	r, st := botRunnerService(t)
	ctx := context.Background()
	createRunnerBot(t, st, ctx, "wf-risk", bot.ExecutionNative, bot.GateAdvisory)
	wf := publishRunnerWorkflow(t, st, ctx, "wf-risk-flow", reviewflow.Config{
		Name: "WF Risk",
		Steps: []reviewflow.Step{
			{ID: "high-only", Bot: "wf-risk", When: reviewflow.When{MinImpactRisk: reviewflow.RiskHigh}},
			{ID: "any-risk", Bot: "wf-risk", When: reviewflow.When{MinImpactRisk: reviewflow.RiskLow}},
		},
	})
	bindRunnerWorkflow(t, st, ctx, wf.ID, "risk")
	pr := &plugin.PRContext{Platform: "github", Owner: "acme", Repo: "risk"}

	_, planLow, err := r.resolveReviewBots(ctx, nil, pr, botTestDiff(), taskKnobs{}, withImpactRisk("low"))
	if err != nil || planLow == nil || len(planLow.Orchestration) != 2 {
		t.Fatalf("low resolve: err=%v plan=%+v", err, planLow)
	}
	if !planLow.Orchestration[0].Skipped || planLow.Orchestration[1].Skipped {
		t.Fatalf("low 风险应跳过 high-only：%+v", planLow.Orchestration)
	}

	_, planHigh, err := r.resolveReviewBots(ctx, nil, pr, botTestDiff(), taskKnobs{}, withImpactRisk("high"))
	if err != nil || planHigh == nil {
		t.Fatalf("high resolve: err=%v", err)
	}
	if planHigh.Orchestration[0].Skipped || planHigh.Orchestration[1].Skipped {
		t.Fatalf("high 风险两步都应参与：%+v", planHigh.Orchestration)
	}

	// 风险未知：fail-open，两步都参与。
	_, planUnknown, err := r.resolveReviewBots(ctx, nil, pr, botTestDiff(), taskKnobs{})
	if err != nil || planUnknown == nil {
		t.Fatalf("unknown resolve: err=%v", err)
	}
	if planUnknown.Orchestration[0].Skipped || planUnknown.Orchestration[1].Skipped {
		t.Fatalf("风险未知应 fail-open：%+v", planUnknown.Orchestration)
	}
}
