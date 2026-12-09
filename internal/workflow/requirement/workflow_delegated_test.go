package requirement

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/oagentkit/llm"
	"github.com/oekit/logx"

	"github.com/yi-nology/argus/internal/dispatch"
	"github.com/yi-nology/argus/internal/domain"
	"github.com/yi-nology/argus/internal/plugin"
)

// requirement_compliance 进入 delegated 时必须先有 Argus 冻结的 AC 基线；
// 没有基线（也无 LLM 可解析）必须 fail-closed，而不是带着 nil Requirement
// 让 Harness 自证。这是 V13.1 修复的信任边界。
func TestRunDelegatedRequirementModeRequiresFrozenBaseline(t *testing.T) {
	reg := dispatch.NewRegistry()
	if err := reg.Register(&dispatch.Registration{
		Manifest: plugin.AgentManifest{Name: "h", Skills: []string{plugin.SkillCodeReview}},
		Plugin:   &orchStubPlugin{name: "h"},
		Enabled:  true,
	}); err != nil {
		t.Fatal(err)
	}
	w := &Workflow{Dispatcher: dispatch.NewDispatcher(reg, logx.Nop()), Log: nopLogger{},
		RepoConfig: plugin.EmptyRepoConfig()}
	_, err := w.RunDelegated(context.Background(), plugin.Task{
		Kind:      domain.TaskKindRequirementCompliance,
		Artifacts: map[string]string{},
	}, llm.NewBudget(1000), "h")
	if err == nil || !strings.Contains(err.Error(), "需求基线") {
		t.Fatalf("requirement 任务无基线必须 fail-closed，得到 %v", err)
	}
}

func TestDelegatedEnvelope(t *testing.T) {
	spec := plugin.RequirementSpec{
		Source: "issue #1",
		ACs:    []plugin.AcceptanceCriterion{{ID: "AC-1", Text: "登录"}},
	}
	report := plugin.ComplianceReport{
		Checks: []plugin.ACCheck{{ID: "AC-1", Status: plugin.ACImplemented, Evidence: "a.go:1"}},
	}
	specRaw, _ := json.Marshal(spec)
	reportRaw, _ := json.Marshal(report)
	outcomes := []dispatch.Outcome{{Result: &plugin.Result{Artifact: map[string]string{
		plugin.ArtifactRequirementSpec:  string(specRaw),
		plugin.ArtifactComplianceReport: string(reportRaw),
		plugin.ArtifactHarnessSummary:   "完成",
	}}}}
	gotSpec, gotReport, summary := delegatedEnvelope(outcomes)
	if gotSpec == nil || gotSpec.ACs[0].ID != "AC-1" {
		t.Fatalf("requirement_spec 解析失真：%+v", gotSpec)
	}
	if gotReport == nil || gotReport.Checks[0].Status != plugin.ACImplemented {
		t.Fatalf("compliance_report 解析失真：%+v", gotReport)
	}
	if summary != "完成" {
		t.Fatalf("summary=%q", summary)
	}
}

func TestDelegatedEnvelopeMissingOrInvalid(t *testing.T) {
	if spec, report, summary := delegatedEnvelope(nil); spec != nil || report != nil || summary != "" {
		t.Fatal("空 outcomes 应返回空 envelope")
	}
	bad := []dispatch.Outcome{{Result: &plugin.Result{Artifact: map[string]string{
		plugin.ArtifactRequirementSpec:  "{",
		plugin.ArtifactComplianceReport: "not-json",
	}}}}
	if spec, report, _ := delegatedEnvelope(bad); spec != nil || report != nil {
		t.Fatal("非法 JSON 应返回 nil（由 AC 门 fail-closed）")
	}
}
