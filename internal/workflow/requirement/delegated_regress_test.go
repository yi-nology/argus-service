// delegated_regress_test.go —— #292/#293 delegated 基线检查点与证据范围核对回归测试。

package requirement

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/oagentkit/llm"
	"github.com/oekit/logx"

	"github.com/yi-nology/argus/internal/dispatch"
	"github.com/yi-nology/argus/internal/domain"
	"github.com/yi-nology/argus/internal/plugin"
)

func delegatedTestWorkflow(t *testing.T, p plugin.AgentPlugin, sink func(map[string]string)) *Workflow {
	t.Helper()
	reg := dispatch.NewRegistry()
	if err := reg.Register(&dispatch.Registration{
		Manifest: p.Manifest(), Plugin: p, Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}
	return &Workflow{
		Dispatcher: dispatch.NewDispatcher(reg, logx.Nop()),
		Merger:     dispatch.NewMerger(nil, logx.Nop()),
		Log:        nopLogger{}, RepoConfig: plugin.EmptyRepoConfig(),
		CheckpointSink: sink,
	}
}

func delegatedFixtures(evidence string) (specRaw, reportRaw string) {
	spec := plugin.RequirementSpec{Source: "issue #1",
		ACs: []plugin.AcceptanceCriterion{{ID: "AC-1", Text: "登录"}}}
	report := plugin.ComplianceReport{Checks: []plugin.ACCheck{
		{ID: "AC-1", Status: plugin.ACImplemented, Evidence: evidence},
	}}
	s, _ := json.Marshal(spec)
	r, _ := json.Marshal(report)
	return string(s), string(r)
}

// #292：baselineFromTask 兼容原生 R1 检查点键与 delegated 冻结基线键。
func TestBaselineFromTaskReadsR1CheckpointKeys(t *testing.T) {
	spec := &plugin.RequirementSpec{ACs: []plugin.AcceptanceCriterion{{ID: "AC-9", Text: "检查点"}}}
	raw, _ := json.Marshal(spec)
	for _, key := range []string{plugin.ArtifactCkptR1Spec, plugin.ArtifactRequirementBaseline} {
		task := plugin.Task{Artifacts: map[string]string{key: string(raw)}}
		got := baselineFromTask(task)
		if got == nil || len(got.ACs) != 1 || got.ACs[0].ID != "AC-9" {
			t.Fatalf("应从 %s 复用冻结基线：%+v", key, got)
		}
	}
}

// #292：RunDelegated 复用 R1 检查点基线（LLM 未装配也不重跑解析）并落 checkpoint。
func TestRunDelegatedReusesR1CheckpointAndSaves(t *testing.T) {
	specRaw, reportRaw := delegatedFixtures("a.go:1")
	p := &orchStubPlugin{name: "h"}
	p.coverage = &plugin.Coverage{FilesTotal: 1, FilesReviewed: 1}
	p.artifact = map[string]string{
		plugin.ArtifactRequirementSpec:  specRaw,
		plugin.ArtifactComplianceReport: reportRaw,
		plugin.ArtifactHarnessSummary:   "完成",
	}
	var saved map[string]string
	w := delegatedTestWorkflow(t, p, func(patch map[string]string) {
		if saved == nil {
			saved = map[string]string{}
		}
		for k, v := range patch {
			saved[k] = v
		}
	})
	task := plugin.Task{
		Kind: domain.TaskKindRequirementCompliance,
		Diff: &plugin.DiffContext{Files: []plugin.DiffFile{{Path: "a.go"}}},
		Artifacts: map[string]string{
			plugin.ArtifactCkptR1Spec: specRaw,
		},
	}
	out, err := w.RunDelegated(context.Background(), task, llm.NewBudget(1000), "h")
	if err != nil {
		t.Fatalf("复用 R1 检查点不应重新解析基线（LLM 未装配也不应报错）：%v", err)
	}
	if out == nil || out.Report == nil || out.Report.Checks[0].Status != plugin.ACImplemented {
		t.Fatalf("委派产出失真：%+v", out)
	}
	if saved[plugin.ArtifactCkptR1Spec] == "" {
		t.Fatalf("delegated 冻结基线应落 checkpoint_r1_spec：%+v", saved)
	}
}

// #293：RunDelegated 证据范围核对——编造（越界）证据降级 unverifiable，
// 不得以 implemented 进入 R5 放行。
func TestRunDelegatedDowngradesOutOfScopeEvidence(t *testing.T) {
	specRaw, reportRaw := delegatedFixtures("ghost.go:99")
	p := &orchStubPlugin{name: "h"}
	p.coverage = &plugin.Coverage{FilesTotal: 1, FilesReviewed: 1}
	p.artifact = map[string]string{
		plugin.ArtifactRequirementSpec:  specRaw,
		plugin.ArtifactComplianceReport: reportRaw,
		plugin.ArtifactHarnessSummary:   "完成",
	}
	w := delegatedTestWorkflow(t, p, nil)
	task := plugin.Task{
		Kind:        domain.TaskKindRequirementCompliance,
		Requirement: &plugin.RequirementSpec{ACs: []plugin.AcceptanceCriterion{{ID: "AC-1", Text: "登录"}}},
		Diff:        &plugin.DiffContext{Files: []plugin.DiffFile{{Path: "a.go"}}},
		Artifacts:   map[string]string{},
	}
	out, err := w.RunDelegated(context.Background(), task, llm.NewBudget(1000), "h")
	if err != nil {
		t.Fatalf("证据降级不应使任务失败：%v", err)
	}
	if out.Report == nil || len(out.Report.Checks) != 1 {
		t.Fatalf("合规报告缺失：%+v", out.Report)
	}
	if got := out.Report.Checks[0].Status; got != plugin.ACUnverifiable {
		t.Fatalf("越界证据应降级 unverifiable，得到 %s", got)
	}
}

// #293：编排 delegated 步骤同样做证据范围核对，降级结果回写 artifact 供
// 完备性门与报告消费。
func TestOrchestrationDelegatedStepEvidenceScope(t *testing.T) {
	base := &plugin.RequirementSpec{ACs: []plugin.AcceptanceCriterion{{ID: "AC-1", Text: "登录"}}}
	specRaw, reportRaw := delegatedFixtures("ghost.go:99")
	steps := []OrchestrationStep{{ID: "d", BotSlug: "p1", BotVersion: 1, Mode: "review", Delegated: true}}
	w, p, _ := orchTestWorkflow(t, steps)
	p.coverage = &plugin.Coverage{FilesTotal: 1, FilesReviewed: 1}
	p.artifact = map[string]string{
		plugin.ArtifactRequirementSpec:  specRaw,
		plugin.ArtifactComplianceReport: reportRaw,
	}
	task := plugin.Task{
		Kind: domain.TaskKindRequirementCompliance, Requirement: base,
		Diff: &plugin.DiffContext{Files: []plugin.DiffFile{{Path: "a.go"}}},
	}
	_, outcomes, _, _, err := w.runOrchestration(context.Background(), task, nil)
	if err != nil {
		t.Fatal(err)
	}
	if outcomes[0].Err != nil || outcomes[0].Result == nil {
		t.Fatalf("委派步骤执行失真：%+v", outcomes[0])
	}
	raw := outcomes[0].Result.Artifact[plugin.ArtifactComplianceReport]
	var report plugin.ComplianceReport
	if err := json.Unmarshal([]byte(raw), &report); err != nil || len(report.Checks) != 1 {
		t.Fatalf("回写后的 compliance_report 不可解析：%q err=%v", raw, err)
	}
	if report.Checks[0].Status != plugin.ACUnverifiable {
		t.Fatalf("编排 delegated 步骤越界证据应降级 unverifiable，得到 %s", report.Checks[0].Status)
	}
}
