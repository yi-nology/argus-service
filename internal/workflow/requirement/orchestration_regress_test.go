// orchestration_regress_test.go —— #286/#287/#288/#290 编排链路回归测试。

package requirement

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/oagentkit/llm"
	"github.com/oekit/logx"

	"github.com/yi-nology/argus/internal/dispatch"
	"github.com/yi-nology/argus/internal/domain"
	"github.com/yi-nology/argus/internal/plugin"
)

// flakyOrchPlugin 首次失败（可重试错误）后续成功，用于受限补审回归。
type flakyOrchPlugin struct {
	name  string
	calls atomic.Int32
	fail  error
}

func (p *flakyOrchPlugin) Manifest() plugin.AgentManifest {
	return plugin.AgentManifest{Name: p.name, Skills: []string{plugin.SkillCodeReview}}
}

func (p *flakyOrchPlugin) Invoke(_ context.Context, _ plugin.Task) (plugin.Result, error) {
	if p.calls.Add(1) == 1 {
		return plugin.Result{}, p.fail
	}
	return plugin.Result{Findings: []domain.Finding{{
		File: "a.go", Line: 3, Severity: plugin.SeverityHigh, Comment: "retry ok",
	}}}, nil
}

func orchWorkflowWithPlugin(t *testing.T, p plugin.AgentPlugin, steps []OrchestrationStep) *Workflow {
	t.Helper()
	reg := dispatch.NewRegistry()
	if err := reg.Register(&dispatch.Registration{Manifest: p.Manifest(), Plugin: p, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	d := dispatch.NewDispatcher(reg, logx.Nop())
	r, _ := reg.Get(p.Manifest().Name)
	for i := range steps {
		if steps[i].Selection.Reg == nil {
			steps[i].Selection = dispatch.Selection{Reg: r, Reason: "test"}
		}
	}
	return &Workflow{
		Dispatcher: d, Merger: dispatch.NewMerger(nil, logx.Nop()), Log: nopLogger{},
		OrchestrationActive: true, OrchestrationSlug: "wf", OrchestrationVersion: 1,
		OrchestrationSteps: steps,
	}
}

// #286：跳过步骤必须带非 nil Registration 的 Selection，完整 finish（R5 完备性
// 裁判 + A/B 对比）不得 nil 解引用 panic。
func TestOrchestrationSkippedStepFullFinish(t *testing.T) {
	steps := []OrchestrationStep{
		{ID: "skip", BotSlug: "p1", BotVersion: 1, Mode: "review", Skipped: true, SkipReason: "when 条件未命中"},
		{ID: "after", BotSlug: "p2", BotVersion: 1, Mode: "review", Needs: []string{"skip"}},
	}
	w, _, _ := orchTestWorkflow(t, steps)
	w.Log = nopLogger{}
	w.Merger = dispatch.NewMerger(nil, logx.Nop())
	w.OrchestrationActive = true
	w.Dispatcher = w.Dispatcher.WithMutexMode(plugin.MutexModeAB)

	sel, _, _, _, err := w.runOrchestration(context.Background(), plugin.Task{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for i, s := range sel {
		if s.Reg == nil {
			t.Fatalf("skipped 步骤 sel[%d] 缺 Registration：%+v", i, s)
		}
	}

	task := plugin.Task{
		ID: "t-skip-1", Kind: domain.TaskKindCodeReview,
		PR: plugin.PRContext{Platform: "github", Owner: "o", Repo: "r", Number: "1"},
	}
	out, err := w.finish(context.Background(), task, nil, plugin.EmptyRepoConfig(), time.Now(), nil, nil, "")
	if err != nil {
		t.Fatalf("skipped 步骤走完整 finish 不应失败：%v", err)
	}
	if out == nil || out.Completeness == nil || !out.Completeness.OK {
		t.Fatalf("语义性跳过不应判完备性失败：%+v", out)
	}
	if out.Workflow == nil || len(out.Workflow.Steps) != 2 {
		t.Fatalf("工作流摘要丢失：%+v", out.Workflow)
	}
	if out.Workflow.Steps[0].Status != "skipped" {
		t.Fatalf("摘要状态应为 skipped：%+v", out.Workflow.Steps[0])
	}
}

// #287：编排分支必须共享 R4 收尾治理——SAST 并入、diff 分片补审、受限补审。
func TestOrchestrationRunsR4Governance(t *testing.T) {
	// SAST 产出并入 outcomes（即使编排步骤全部 skipped 也不得被提前 return 绕过）。
	steps := []OrchestrationStep{
		{ID: "skip", BotSlug: "p1", BotVersion: 1, Mode: "review", Skipped: true, SkipReason: "when 条件未命中"},
	}
	w, _, _ := orchTestWorkflow(t, steps)
	w.OrchestrationActive = true
	sast := dispatch.Outcome{Name: "sast:gitleaks", Result: &plugin.Result{Findings: []domain.Finding{{
		File: "a.go", Line: 1, Severity: plugin.SeverityHigh, Comment: "secret leak",
	}}}}
	w.SASTOutcomes = []dispatch.Outcome{sast}
	_, outcomes, _, _, _ := dispatchR4(w, context.Background(), plugin.Task{}, nil, nil, []string{"a.go"}, nil)
	found := false
	for _, o := range outcomes {
		if o.Name == "sast:gitleaks" {
			found = true
		}
	}
	if !found {
		t.Fatalf("编排分支必须并入 SAST outcomes：%+v", outcomes)
	}

	// diff 分片补审：超预算未审文件经编排分支同样补审。
	w2, _, _ := orchTestWorkflow(t, []OrchestrationStep{
		{ID: "a", BotSlug: "p1", BotVersion: 1, Mode: "review"},
	})
	w2.OrchestrationActive = true
	w2.DiffShardReview = true
	task := plugin.Task{Diff: &plugin.DiffContext{
		Truncated: true, Omitted: []plugin.DiffChunk{{Path: "big.go", Text: "+x"}},
		Unreviewed: []string{"big.go"},
	}}
	_, outcomes2, _, _, _ := dispatchR4(w2, context.Background(), task, nil, nil, []string{"big.go"}, nil)
	if len(outcomes2) < 2 {
		t.Fatalf("编排分支应执行 diff 分片补审并追加 outcomes：%+v", outcomes2)
	}
	if !w2.diffShardCovered["big.go"] {
		t.Fatalf("分片补审覆盖集合缺失：%+v", w2.diffShardCovered)
	}
}

// #287（受限补审）：失败的可恢复编排步骤在剩余预算内重试一次。
func TestOrchestrationCompletenessRetry(t *testing.T) {
	flaky := &flakyOrchPlugin{name: "bot:p1", fail: errors.New("connection reset by peer")}
	steps := []OrchestrationStep{{ID: "a", BotSlug: "p1", BotVersion: 1, Mode: "review"}}
	w := orchWorkflowWithPlugin(t, flaky, steps)
	w.CompletenessRetry = true
	_, outcomes, _, retryNotes, _ := dispatchR4(w, context.Background(), plugin.Task{}, llm.NewBudget(100_000), nil, nil, nil)
	if len(outcomes) != 1 || outcomes[0].Err != nil || outcomes[0].Result == nil {
		t.Fatalf("受限补审后应成功产出：%+v", outcomes)
	}
	if len(retryNotes) == 0 || !strings.Contains(strings.Join(retryNotes, "；"), "重试成功") {
		t.Fatalf("受限补审应留注记：%v", retryNotes)
	}
	if flaky.calls.Load() != 2 {
		t.Fatalf("应执行原始 + 补审各一次，得到 %d", flaky.calls.Load())
	}
}

// #288：步骤摘要 Note 与下游 skipped 原因不得含凭据原文（经 result_json 泄漏）。
func TestOrchestrationSummaryRedactsSecrets(t *testing.T) {
	secret := "https://x-access-token:ghp_SuperSecretToken123456@github.com/o/r.git"
	failP := &flakyOrchPlugin{name: "bot:p1", fail: errors.New("clone failed: " + secret)}
	steps := []OrchestrationStep{
		{ID: "a", BotSlug: "p1", BotVersion: 1, Mode: "review"},
		{ID: "b", BotSlug: "p1", BotVersion: 1, Mode: "review", Needs: []string{"a"}},
	}
	w := orchWorkflowWithPlugin(t, failP, steps)
	_, outcomes, summaries, _, err := w.runOrchestration(context.Background(), plugin.Task{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(summaries[0].Note, "ghp_SuperSecretToken123456") {
		t.Fatalf("步骤摘要 Note 泄漏凭据：%q", summaries[0].Note)
	}
	if summaries[0].Note == "" {
		t.Fatalf("失败步骤摘要应保留可读原因：%+v", summaries[0])
	}
	if strings.Contains(outcomes[1].SkippedReason, "ghp_SuperSecretToken123456") {
		t.Fatalf("下游 skipped 原因泄漏凭据：%q", outcomes[1].SkippedReason)
	}
	// 普通错误串仍可读（脱敏不吞原因）。
	if !strings.Contains(summaries[1].Note, "required 上游") {
		t.Fatalf("下游 skipped Note 应说明原因：%q", summaries[1].Note)
	}
}

// #290：并行步骤子预算预留式分配——合计不得超过任务级剩余额度。
func TestOrchestrationParallelStepBudgetReservation(t *testing.T) {
	steps := []OrchestrationStep{
		{ID: "a", BotSlug: "p1", BotVersion: 1, Mode: "review"},
		{ID: "b", BotSlug: "p2", BotVersion: 1, Mode: "review"},
	}
	// 场景 1：任务级剩余足够覆盖两步子预算——两步并行各自拿满配置上限。
	w, p1, p2 := orchTestWorkflow(t, steps)
	w.OrchestrationStepTokens = 3000
	p1.budgetAdd = 1000
	p2.budgetAdd = 1000
	parent := llm.NewBudget(10_000)
	_, _, summaries, _, err := w.runOrchestration(context.Background(), plugin.Task{}, parent)
	if err != nil {
		t.Fatal(err)
	}
	if got := int(p1.seenLimit.Load()) + int(p2.seenLimit.Load()); got != 6000 {
		t.Fatalf("两步各应拿到 3000 子预算（合计 6000），得到 %d", got)
	}
	for _, s := range summaries {
		if s.TokensUsed != 1000 {
			t.Fatalf("步骤用量应如实结算为 1000：%+v", s)
		}
	}
	if parent.Used() != 2000 {
		t.Fatalf("任务级累计应为实际用量 2000，得到 %d", parent.Used())
	}

	// 场景 2：任务级剩余只够一步（此前并行两步各读到同一份 Remaining 而放大 2 倍）。
	w2, q1, q2 := orchTestWorkflow(t, steps)
	w2.OrchestrationStepTokens = 6000
	q1.budgetAdd = 1000
	q2.budgetAdd = 1000
	tight := llm.NewBudget(6000)
	if _, _, _, _, err := w2.runOrchestration(context.Background(), plugin.Task{}, tight); err != nil {
		t.Fatal(err)
	}
	allocated := int(q1.seenLimit.Load()) + int(q2.seenLimit.Load())
	if allocated > 6000 {
		t.Fatalf("并行步骤子预算合计 %d 超过任务级剩余 6000（预算被放大）", allocated)
	}
	if allocated != 6000 {
		t.Fatalf("应把 6000 额度完整分配给首个获得预留的步骤，得到 %d", allocated)
	}
	if tight.Used() > 6000 {
		t.Fatalf("任务级用量 %d 超过预算上限 6000", tight.Used())
	}
}
