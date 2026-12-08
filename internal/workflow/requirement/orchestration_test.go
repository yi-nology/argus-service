package requirement

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/oekit/logx"

	"github.com/yi-nology/argus/internal/dispatch"
	"github.com/yi-nology/argus/internal/domain"
	"github.com/yi-nology/argus/internal/plugin"
)

type orchStubPlugin struct {
	name     string
	mu       sync.Mutex
	inputs   map[string]string
	calls    atomic.Int32
	inFlight atomic.Int32
	maxIn    atomic.Int32
	delay    time.Duration
}

func (p *orchStubPlugin) Manifest() plugin.AgentManifest {
	return plugin.AgentManifest{Name: p.name, Skills: []string{plugin.SkillCodeReview}}
}

func (p *orchStubPlugin) Invoke(_ context.Context, task plugin.Task) (plugin.Result, error) {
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
	p.mu.Unlock()
	p.calls.Add(1)
	if p.delay > 0 {
		time.Sleep(p.delay)
	}
	p.inFlight.Add(-1)
	return plugin.Result{Findings: []domain.Finding{{
		File: "a.go", Line: 1, Severity: plugin.SeverityHigh,
		Comment: "finding from " + p.name,
	}}}, nil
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

	// 缺失输入：cross_review 的 input_from 指向被排除的步骤（runner 侧过滤后）
	steps2 := []OrchestrationStep{
		{ID: "base", BotSlug: "p1", BotVersion: 1, Mode: "review"},
		{ID: "cross", BotSlug: "p2", BotVersion: 1, Mode: "cross_review",
			Needs: []string{"base"}, InputFrom: []string{"ghost"}},
	}
	w2, _, _ := orchTestWorkflow(t, steps2)
	_, _, _, notes, err := w2.runOrchestration(context.Background(), plugin.Task{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(notes) != 1 || !strings.Contains(notes[0], "ghost") {
		t.Fatalf("missing input note=%v", notes)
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
