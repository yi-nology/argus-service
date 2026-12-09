package runner

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/yi-nology/argus/internal/bot"
	"github.com/yi-nology/argus/internal/domain"
	"github.com/yi-nology/argus/internal/plugin"
	"github.com/yi-nology/argus/internal/reviewflow"
	"github.com/yi-nology/argus/internal/storage"
)

func publishRunnerBotV2(t *testing.T, st *storage.Store, ctx context.Context, rb *storage.ReviewBot, instructions string) {
	t.Helper()
	cfg := bot.Config{
		SchemaVersion: bot.SchemaV1, Slug: rb.Slug, Name: rb.Name, Role: bot.RoleGeneral,
		Harness: rb.Harness, ExecutionMode: bot.ExecutionNative, GateMode: bot.GateAdvisory,
		Instructions: instructions,
		Triggers:     bot.Triggers{Paths: []string{"**/*.go"}, Match: bot.MatchAny},
		Execution:    bot.Execution{TimeoutSeconds: 120, Sandbox: bot.SandboxReadonly, MaxReviewN: 1},
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	cur, err := st.GetReviewBot(ctx, rb.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.PublishReviewBotVersion(ctx, rb.ID, cur.CurrentVersion, string(raw), "", "tester"); err != nil {
		t.Fatal(err)
	}
}

// 同 head 重试复用任务快照：重试期间 Bot 升版不改审查口径；head 变化才重解析。
func TestReviewPlanSnapshotFreezesBotVersion(t *testing.T) {
	r, st := botRunnerService(t)
	ctx := context.Background()
	rb := createRunnerBot(t, st, ctx, "snap-bot", bot.ExecutionNative, bot.GateAdvisory)
	bindRunnerBot(t, st, ctx, rb.ID, "snap")
	task := storage.NewTask(domain.TaskKindCodeReview, "github", "acme", "snap", "1")
	task.HeadSHA = "sha-1"
	if err := st.CreateTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	pr := &plugin.PRContext{Platform: "github", Owner: "acme", Repo: "snap", HeadSHA: "sha-1"}

	_, plan, err := r.resolveReviewBots(ctx, task, pr, botTestDiff(), taskKnobs{})
	if err != nil || plan == nil || len(plan.Bots) != 1 || plan.Bots[0].Version != 1 {
		t.Fatalf("首次解析应 v1：err=%v plan=%+v", err, plan)
	}
	publishRunnerBotV2(t, st, ctx, rb, "v2 指令")

	// 重读任务（快照已落库）→ 同 head 仍用 v1。
	task2, err := st.GetTask(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	_, plan2, err := r.resolveReviewBots(ctx, task2, pr, botTestDiff(), taskKnobs{})
	if err != nil || plan2 == nil || len(plan2.Bots) != 1 || plan2.Bots[0].Version != 1 {
		t.Fatalf("重试应冻结 v1：err=%v plan=%+v", err, plan2)
	}

	// head 变化 → 快照失效，重新解析到 v2。
	pr2 := &plugin.PRContext{Platform: "github", Owner: "acme", Repo: "snap", HeadSHA: "sha-2"}
	_, plan3, err := r.resolveReviewBots(ctx, task2, pr2, botTestDiff(), taskKnobs{})
	if err != nil || plan3 == nil || len(plan3.Bots) != 1 || plan3.Bots[0].Version != 2 {
		t.Fatalf("head 变化应重解析到 v2：err=%v plan=%+v", err, plan3)
	}
}

// 工作流计划快照：步骤版本与 skipped 状态在重试时原样保留。
func TestReviewPlanSnapshotFreezesWorkflowSteps(t *testing.T) {
	r, st := botRunnerService(t)
	ctx := context.Background()
	rb := createRunnerBot(t, st, ctx, "wf-snap", bot.ExecutionNative, bot.GateAdvisory)
	wf := publishRunnerWorkflow(t, st, ctx, "wf-snap-flow", reviewflow.Config{
		Name: "WF Snap",
		Steps: []reviewflow.Step{
			{ID: "base", Bot: "wf-snap"},
			{ID: "cross", Bot: "wf-snap", Mode: reviewflow.ModeCrossReview,
				Needs: []string{"base"}, InputFrom: []string{"base"}},
			{ID: "py", Bot: "wf-snap", When: reviewflow.When{Paths: []string{"**/*.py"}}},
		},
	})
	bindRunnerWorkflow(t, st, ctx, wf.ID, "wfsnap")
	task := storage.NewTask(domain.TaskKindCodeReview, "github", "acme", "wfsnap", "1")
	task.HeadSHA = "sha-1"
	if err := st.CreateTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	pr := &plugin.PRContext{Platform: "github", Owner: "acme", Repo: "wfsnap", HeadSHA: "sha-1"}

	_, plan, err := r.resolveReviewBots(ctx, task, pr, botTestDiff(), taskKnobs{})
	if err != nil || plan == nil || plan.WorkflowVer != 1 || len(plan.Orchestration) != 3 {
		t.Fatalf("首次解析失真：err=%v plan=%+v", err, plan)
	}
	if !plan.Orchestration[2].Skipped || plan.Orchestration[1].BotVersion != 1 {
		t.Fatalf("步骤计划失真：%+v", plan.Orchestration)
	}
	publishRunnerBotV2(t, st, ctx, rb, "v2 指令")

	task2, err := st.GetTask(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	_, plan2, err := r.resolveReviewBots(ctx, task2, pr, botTestDiff(), taskKnobs{})
	if err != nil || plan2 == nil || plan2.WorkflowVer != 1 {
		t.Fatalf("重试解析失真：err=%v plan=%+v", err, plan2)
	}
	if plan2.Orchestration[1].BotVersion != 1 || !plan2.Orchestration[2].Skipped {
		t.Fatalf("快照应冻结版本与 skipped 状态：%+v", plan2.Orchestration)
	}
	if len(plan2.Orchestration[1].Needs) != 1 || plan2.Orchestration[1].Needs[0] != "base" {
		t.Fatalf("快照应保留依赖边：%+v", plan2.Orchestration[1])
	}
}
