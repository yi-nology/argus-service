package requirement

import (
	"encoding/json"
	"testing"

	"github.com/yi-nology/argus/internal/dispatch"
	"github.com/yi-nology/argus/internal/plugin"
)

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
