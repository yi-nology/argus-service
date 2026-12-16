package requirement

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/oagentkit/llm"
	"github.com/oekit/logx"

	"github.com/yi-nology/argus/internal/dispatch"
	"github.com/yi-nology/argus/internal/domain"
	"github.com/yi-nology/argus/internal/plugin"
)

type orchStubPlugin struct {
	name     string
	mu       sync.Mutex
	inputs   map[string]string
	labels   map[string]map[string]string
	calls    atomic.Int32
	inFlight atomic.Int32
	maxIn    atomic.Int32
	delay    time.Duration
	// V13-c 测试钩子：覆盖/产物/子预算用量。
	coverage  *plugin.Coverage
	artifact  map[string]string
	budgetAdd int
	seenLimit atomic.Int32
}

func (p *orchStubPlugin) Manifest() plugin.AgentManifest {
	return plugin.AgentManifest{Name: p.name, Skills: []string{plugin.SkillCodeReview}}
}

func (p *orchStubPlugin) Invoke(ctx context.Context, task plugin.Task) (plugin.Result, error) {
	n := p.inFlight.Add(1)
	for {
		m := p.maxIn.Load()
		if n <= m || p.maxIn.CompareAndSwap(m, n) {
			break
		}
	}
	step := task.Artifacts["workflow_step"]
	p.mu.Lock()
	if p.inputs == nil {
		p.inputs = map[string]string{}
	}
	p.inputs[step] = task.Artifacts[plugin.ArtifactWorkflowInput]
	if lbl := llm.UsageLabelsFrom(ctx); lbl != nil {
		if p.labels == nil {
			p.labels = map[string]map[string]string{}
		}
		p.labels[step] = lbl
	}
	p.mu.Unlock()
	p.calls.Add(1)
	if p.delay > 0 {
		time.Sleep(p.delay)
	}
	p.inFlight.Add(-1)
	if task.Budget != nil {
		p.seenLimit.Store(int32(task.Budget.Limit()))
		if p.budgetAdd > 0 {
			task.Budget.Add(p.budgetAdd)
		}
	}
	res := plugin.Result{
		Findings: []domain.Finding{{
			File: "a.go", Line: 1, Severity: plugin.SeverityHigh,
			Comment: "finding from " + p.name,
		}},
		Coverage: p.coverage,
		Artifact: p.artifact,
	}
	return res, nil
}

func orchTestWorkflow(t *testing.T, steps []OrchestrationStep) (*Workflow, *orchStubPlugin, *orchStubPlugin) {
	t.Helper()
	p1 := &orchStubPlugin{name: "p1", delay: 20 * time.Millisecond}
	p2 := &orchStubPlugin{name: "p2", delay: 20 * time.Millisecond}
	reg := dispatch.NewRegistry()
	for _, p := range []*orchStubPlugin{p1, p2} {
		if err := reg.Register(&dispatch.Registration{
			Manifest: p.Manifest(), Plugin: p, Enabled: true,
		}); err != nil {
			t.Fatal(err)
		}
	}
	d := dispatch.NewDispatcher(reg, logx.Nop())
	sel := func(name string) dispatch.Selection {
		r, _ := reg.Get(name)
		return dispatch.Selection{Reg: r, Reason: "test"}
	}
	for i := range steps {
		switch steps[i].BotSlug {
		case "p1":
			steps[i].Selection = sel("p1")
		case "p2":
			steps[i].Selection = sel("p2")
		}
	}
	w := &Workflow{Dispatcher: d, OrchestrationSlug: "wf", OrchestrationVersion: 1,
		OrchestrationMaxParallel: 2, OrchestrationSteps: steps}
	return w, p1, p2
}

func TestRunOrchestrationSerialCrossReview(t *testing.T) {
	steps := []OrchestrationStep{
		{ID: "base", BotSlug: "p1", BotVersion: 1, Mode: "review"},
		{ID: "cross", BotSlug: "p2", BotVersion: 1, Mode: "cross_review",
			Needs: []string{"base"}, InputFrom: []string{"base"}},
	}
	w, _, p2 := orchTestWorkflow(t, steps)
	sel, outcomes, summaries, notes, err := w.runOrchestration(context.Background(), plugin.Task{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(sel) != 2 || len(outcomes) != 2 || len(summaries) != 2 {
		t.Fatalf("sel=%d outcomes=%d summaries=%d", len(sel), len(outcomes), len(summaries))
	}
	if summaries[0].ID != "base" || summaries[1].ID != "cross" ||
		summaries[1].Status != string(plugin.StatusCompleted) || summaries[1].Findings != 1 {
		t.Fatalf("summaries=%+v", summaries)
	}
	if !strings.Contains(p2.inputs["cross"], "finding from p1") {
		t.Fatalf("cross review input missing upstream findings: %q", p2.inputs["cross"])
	}
	if len(notes) != 0 {
		t.Fatalf("notes=%v", notes)
	}
	if outcomes[1].Result == nil || outcomes[1].Result.Findings[0].Comment != "finding from p2" {
		t.Fatalf("outcome[1]=%+v", outcomes[1])
	}
}

// 缺失/跳过上游：cross_review 不得在无输入时独立执行（V13.1 required 语义）。
func TestRunOrchestrationParallelAndMissingInput(t *testing.T) {
	steps := []OrchestrationStep{
		{ID: "a", BotSlug: "p1", BotVersion: 1, Mode: "review"},
		{ID: "b", BotSlug: "p1", BotVersion: 1, Mode: "review"},
	}
	w, p1, _ := orchTestWorkflow(t, steps)
	_, _, _, _, err := w.runOrchestration(context.Background(), plugin.Task{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if p1.maxIn.Load() < 2 {
		t.Fatalf("steps should run in parallel: maxIn=%d", p1.maxIn.Load())
	}

	// input_from 指向不存在/被跳过的步骤：该步显式 skipped，不得独立执行。
	steps2 := []OrchestrationStep{
		{ID: "base", BotSlug: "p1", BotVersion: 1, Mode: "review"},
		{ID: "cross", BotSlug: "p2", BotVersion: 1, Mode: "cross_review",
			Needs: []string{"base"}, InputFrom: []string{"ghost"}},
	}
	w2, _, p2 := orchTestWorkflow(t, steps2)
	_, outcomes, summaries, _, err := w2.runOrchestration(context.Background(), plugin.Task{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if p2.calls.Load() != 0 {
		t.Fatal("input_from 缺失时 cross_review 不得执行")
	}
	if outcomes[1].SkippedReason == "" || !outcomes[1].ExpectedSkip ||
		!strings.Contains(outcomes[1].SkippedReason, "ghost") {
		t.Fatalf("应显式 skipped 并标注缺失输入：%+v", outcomes[1])
	}
	if summaries[1].Status != "skipped" {
		t.Fatalf("摘要应标 skipped：%+v", summaries[1])
	}
}

// 条件未命中的上游 → 下游 required 依赖传播 skipped；无依赖步骤照常执行。
func TestRunOrchestrationRequiredDependencyPropagatesSkip(t *testing.T) {
	steps := []OrchestrationStep{
		{ID: "a", BotSlug: "p1", BotVersion: 1, Mode: "review",
			Skipped: true, SkipReason: "when 条件未命中"},
		{ID: "b", BotSlug: "p2", BotVersion: 1, Mode: "review", Needs: []string{"a"}},
		{ID: "c", BotSlug: "p2", BotVersion: 1, Mode: "review"},
	}
	w, p1, p2 := orchTestWorkflow(t, steps)
	_, outcomes, summaries, _, err := w.runOrchestration(context.Background(), plugin.Task{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if p1.calls.Load() != 0 {
		t.Fatal("条件未命中的步骤不得执行")
	}
	if outcomes[0].SkippedReason == "" || !outcomes[0].ExpectedSkip {
		t.Fatalf("上游应显式 skipped：%+v", outcomes[0])
	}
	if outcomes[1].SkippedReason == "" || !strings.Contains(outcomes[1].SkippedReason, "required 上游") {
		t.Fatalf("下游 required 依赖应传播 skipped：%+v", outcomes[1])
	}
	if outcomes[2].Result == nil {
		t.Fatalf("无依赖步骤应照常执行：%+v", outcomes[2])
	}
	if summaries[1].Status != "skipped" || summaries[2].Status != string(plugin.StatusCompleted) {
		t.Fatalf("摘要状态失真：%+v", summaries)
	}
	if p2.calls.Load() != 1 {
		t.Fatalf("p2 只应被无依赖步骤调用一次，得到 %d", p2.calls.Load())
	}
}

func TestOrchestrationLayersCycle(t *testing.T) {
	steps := []OrchestrationStep{
		{ID: "a", Needs: []string{"b"}},
		{ID: "b", Needs: []string{"a"}},
	}
	if _, err := orchestrationLayers(steps); err == nil || !strings.Contains(err.Error(), "环") {
		t.Fatalf("cycle: %v", err)
	}
	if _, err := orchestrationLayers([]OrchestrationStep{{ID: "a", Needs: []string{"nope"}}}); err == nil {
		t.Fatal("missing dep should error")
	}
}

// dispatchR4 编排分支：OrchestrationActive 时跳过 SelectCtx/checkpoint，直接
// 拓扑执行并把摘要挂到 w.orchestrationRun（供 finish 输出到报告）。
func TestDispatchR4UsesOrchestration(t *testing.T) {
	steps := []OrchestrationStep{
		{ID: "a", BotSlug: "p1", BotVersion: 1, Mode: "review"},
		{ID: "b", BotSlug: "p2", BotVersion: 1, Mode: "review", Needs: []string{"a"}},
	}
	w, _, _ := orchTestWorkflow(t, steps)
	w.OrchestrationActive = true
	sel, outcomes, pruned, retryNotes, notes := dispatchR4(w, context.Background(), plugin.Task{}, nil, nil, nil, nil)
	if len(sel) != 2 || len(outcomes) != 2 || len(pruned) != 0 || len(retryNotes) != 0 || len(notes) != 0 {
		t.Fatalf("dispatchR4 orchestration: sel=%d outcomes=%d pruned=%v retry=%v notes=%v",
			len(sel), len(outcomes), pruned, retryNotes, notes)
	}
	if w.orchestrationRun == nil || w.orchestrationRun.Slug != "wf" || len(w.orchestrationRun.Steps) != 2 {
		t.Fatalf("orchestrationRun=%+v", w.orchestrationRun)
	}
}

// V13-c：delegated 步骤经 Harness 生命周期执行，覆盖必须与 Argus 范围对账。
func TestRunOrchestrationDelegatedStepCoverage(t *testing.T) {
	steps := []OrchestrationStep{{ID: "d", BotSlug: "p1", BotVersion: 1, Mode: "review", Delegated: true}}
	w, p1, _ := orchTestWorkflow(t, steps)
	p1.coverage = &plugin.Coverage{} // 无 diff → 范围基数 0
	_, outcomes, summaries, _, err := w.runOrchestration(context.Background(),
		plugin.Task{Kind: domain.TaskKindCodeReview}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if outcomes[0].Err != nil || outcomes[0].Result == nil {
		t.Fatalf("委派步骤执行失真：%+v", outcomes[0])
	}
	if !summaries[0].Delegated {
		t.Fatalf("摘要应标记 delegated：%+v", summaries[0])
	}

	// 自报分母与范围不一致 → 该步记执行失败（不允许 APPROVE 白放）。
	w2, p2, _ := orchTestWorkflow(t, steps)
	p2.coverage = &plugin.Coverage{FilesTotal: 2, FilesReviewed: 2}
	_, outcomes2, summaries2, _, err := w2.runOrchestration(context.Background(),
		plugin.Task{Kind: domain.TaskKindCodeReview}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if outcomes2[0].Err == nil || !strings.Contains(outcomes2[0].Err.Error(), "对账") {
		t.Fatalf("分母不一致应失败：%+v", outcomes2[0])
	}
	if summaries2[0].Status != string(plugin.StatusFailed) {
		t.Fatalf("摘要状态应 failed：%+v", summaries2[0])
	}
}

// V13-c：requirement 委派步骤必须忠于 Argus 冻结的 AC 基线。
func TestRunOrchestrationDelegatedStepBaseline(t *testing.T) {
	base := &plugin.RequirementSpec{ACs: []plugin.AcceptanceCriterion{{ID: "AC-1", Text: "登录"}}}
	specRaw, _ := json.Marshal(base)
	reportRaw, _ := json.Marshal(&plugin.ComplianceReport{Checks: []plugin.ACCheck{
		{ID: "AC-1", Status: plugin.ACImplemented, Evidence: "a.go:1"},
	}})
	steps := []OrchestrationStep{{ID: "d", BotSlug: "p1", BotVersion: 1, Mode: "review", Delegated: true}}

	w, p1, _ := orchTestWorkflow(t, steps)
	p1.coverage = &plugin.Coverage{}
	p1.artifact = map[string]string{
		plugin.ArtifactRequirementSpec:  string(specRaw),
		plugin.ArtifactComplianceReport: string(reportRaw),
	}
	task := plugin.Task{Kind: domain.TaskKindRequirementCompliance, Requirement: base}
	_, outcomes, _, _, err := w.runOrchestration(context.Background(), task, nil)
	if err != nil {
		t.Fatal(err)
	}
	if outcomes[0].Err != nil {
		t.Fatalf("忠于基线的委派不应失败：%+v", outcomes[0].Err)
	}

	// 漏基线 AC → 该步失败。
	altered := &plugin.RequirementSpec{ACs: []plugin.AcceptanceCriterion{{ID: "AC-2", Text: "登录"}}}
	alteredRaw, _ := json.Marshal(altered)
	w2, p2, _ := orchTestWorkflow(t, steps)
	p2.coverage = &plugin.Coverage{}
	p2.artifact = map[string]string{
		plugin.ArtifactRequirementSpec:  string(alteredRaw),
		plugin.ArtifactComplianceReport: string(reportRaw),
	}
	_, outcomes2, _, _, err := w2.runOrchestration(context.Background(), task, nil)
	if err != nil {
		t.Fatal(err)
	}
	if outcomes2[0].Err == nil || !strings.Contains(outcomes2[0].Err.Error(), "基线") {
		t.Fatalf("改写基线应失败：%+v", outcomes2[0])
	}
}

// V13-c：步骤级 token 子预算生效并回灌任务级累计器。
func TestRunOrchestrationStepTokenBudget(t *testing.T) {
	steps := []OrchestrationStep{{ID: "d", BotSlug: "p1", BotVersion: 1, Mode: "review"}}
	w, p1, _ := orchTestWorkflow(t, steps)
	w.OrchestrationStepTokens = 1000
	p1.budgetAdd = 300
	parent := llm.NewBudget(10_000)
	_, _, summaries, _, err := w.runOrchestration(context.Background(), plugin.Task{}, parent)
	if err != nil {
		t.Fatal(err)
	}
	if summaries[0].TokensUsed != 300 {
		t.Fatalf("步骤用量应 300：%+v", summaries[0])
	}
	if parent.Used() != 300 {
		t.Fatalf("用量应回灌任务级预算：%d", parent.Used())
	}
	if got := p1.seenLimit.Load(); got != 1000 {
		t.Fatalf("子预算上限应为步骤配置 1000：%d", got)
	}

	// 任务级剩余额度低于步骤预算时，子预算必须收窄到剩余额度。
	w2, p2, _ := orchTestWorkflow(t, steps)
	w2.OrchestrationStepTokens = 1000
	p2.budgetAdd = 300
	tight := llm.NewBudget(250)
	if _, _, _, _, err := w2.runOrchestration(context.Background(), plugin.Task{}, tight); err != nil {
		t.Fatal(err)
	}
	if got := p2.seenLimit.Load(); got != 250 {
		t.Fatalf("子预算应被任务剩余额度钳制为 250：%d", got)
	}
}

// V13-c 报告成本分解：步骤执行 ctx 携带归因标签（wf_step/agent）——插件内
// LLM 调用的 UsageRecord.Labels 据此归因，runner 可把成本聚合回步骤。
func TestRunOrchestrationStepUsageLabels(t *testing.T) {
	steps := []OrchestrationStep{
		{ID: "base", BotSlug: "p1", BotVersion: 1, Mode: "review"},
		{ID: "sec", BotSlug: "p2", BotVersion: 1, Mode: "review"},
	}
	w, p1, p2 := orchTestWorkflow(t, steps)
	if _, _, _, _, err := w.runOrchestration(context.Background(), plugin.Task{}, nil); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		p    *orchStubPlugin
		step string
	}{{p1, "base"}, {p2, "sec"}} {
		tc.p.mu.Lock()
		got := tc.p.labels[tc.step]
		tc.p.mu.Unlock()
		if got["wf_step"] != tc.step {
			t.Fatalf("步骤 %s 归因标签 wf_step=%v", tc.step, got)
		}
		if got["agent"] != tc.p.name {
			t.Fatalf("步骤 %s 归因标签 agent=%v want %s", tc.step, got, tc.p.name)
		}
	}
}
