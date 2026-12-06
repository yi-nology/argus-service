package adapter_acpx

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/oagentkit/llm"
	"github.com/oekit/logx"

	"github.com/yi-nology/argus/internal/plugin"
)

func TestParseHarnessEnvelope(t *testing.T) {
	out := plugin.HarnessOutput{
		SchemaVersion: plugin.HarnessSchemaV1,
		Status:        plugin.StatusCompleted,
		Summary:       "完成",
		Findings: []plugin.HarnessFinding{{
			File: "a.go", Line: 1, Severity: "high", Comment: "x",
		}},
		Coverage: &plugin.Coverage{FilesTotal: 2, FilesReviewed: 2},
		RequirementSpec: &plugin.RequirementSpec{
			Source: "issue #1",
			ACs:    []plugin.AcceptanceCriterion{{ID: "AC-1", Text: "登录"}},
		},
		ComplianceReport: &plugin.ComplianceReport{
			Checks: []plugin.ACCheck{{ID: "AC-1", Status: plugin.ACImplemented, Evidence: "a.go:1"}},
		},
		Usage: &plugin.HarnessUsage{Reported: true, InputTokens: 10, OutputTokens: 5},
	}
	raw, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	res, usage, ok, err := parseHarnessEnvelope(string(raw), "codex")
	if err != nil || !ok {
		t.Fatalf("envelope 应解析成功：ok=%v err=%v", ok, err)
	}
	if res.Status != plugin.StatusCompleted || len(res.Findings) != 1 || res.Findings[0].By != "codex" {
		t.Fatalf("结果映射失真：%+v", res)
	}
	if res.Coverage == nil || res.Coverage.FilesTotal != 2 {
		t.Fatalf("coverage 丢失：%+v", res.Coverage)
	}
	if res.Artifact[plugin.ArtifactRequirementSpec] == "" || res.Artifact[plugin.ArtifactComplianceReport] == "" {
		t.Fatalf("R1/R3 artifact 缺失：%+v", res.Artifact)
	}
	if res.Artifact[plugin.ArtifactHarnessSummary] != "完成" {
		t.Fatalf("summary artifact 失真：%+v", res.Artifact)
	}
	if usage == nil || !usage.Reported || usage.InputTokens != 10 {
		t.Fatalf("usage 失真：%+v", usage)
	}
	if !strings.Contains(res.Notes, "完成") {
		t.Fatalf("notes 应含 summary：%q", res.Notes)
	}
}

func TestParseHarnessEnvelopeSkipsLegacy(t *testing.T) {
	if _, _, ok, err := parseHarnessEnvelope(`[{"file":"a.go","line":1,"severity":"low","comment":"x"}]`, "codex"); ok || err != nil {
		t.Fatalf("非 envelope 不应接管：ok=%v err=%v", ok, err)
	}
}

func TestParseHarnessEnvelopeRejectsInvalid(t *testing.T) {
	bad := `{"schema_version":"argus.harness.review/v1","status":"completed","findings":[{"file":"a.go","line":1,"severity":"zebra","comment":"x"}]}`
	_, _, ok, err := parseHarnessEnvelope(bad, "codex")
	if !ok || err == nil {
		t.Fatalf("非法 envelope 应 fail-closed：ok=%v err=%v", ok, err)
	}
}

func TestHarnessEnvelopeResult(t *testing.T) {
	out := plugin.HarnessOutput{
		SchemaVersion: plugin.HarnessSchemaV1,
		Status:        plugin.StatusCompleted,
		Summary:       "完成",
		Usage:         &plugin.HarnessUsage{Reported: true, InputTokens: 10, OutputTokens: 5},
	}
	raw, _ := json.Marshal(out)
	budget := llm.NewBudget(100)
	res, ok, err := harnessEnvelopeResult(string(raw), "codex", "codex", budget, logx.Nop())
	if !ok || err != nil || res.Status != plugin.StatusCompleted {
		t.Fatalf("envelope 分支失真：ok=%v err=%v res=%+v", ok, err, res)
	}
	if budget.Used() != 15 {
		t.Fatalf("usage 应记账 15 tokens，得到 %d", budget.Used())
	}

	if _, ok, err := harnessEnvelopeResult("[]", "codex", "codex", nil, logx.Nop()); ok || err != nil {
		t.Fatalf("非 envelope 不应接管：ok=%v err=%v", ok, err)
	}
	if _, ok, err := harnessEnvelopeResult(`{"schema_version":"argus.harness.review/v1","status":"completed","findings":[{"file":"a.go","line":1,"severity":"zebra","comment":"x"}]}`,
		"codex", "codex", nil, logx.Nop()); !ok || err == nil {
		t.Fatalf("非法 envelope 应 fail-closed：ok=%v err=%v", ok, err)
	}

	noUsage := plugin.HarnessOutput{SchemaVersion: plugin.HarnessSchemaV1, Status: plugin.StatusCompleted}
	raw2, _ := json.Marshal(noUsage)
	budget2 := llm.NewBudget(100)
	if _, _, err := harnessEnvelopeResult(string(raw2), "codex", "codex", budget2, logx.Nop()); err != nil {
		t.Fatal(err)
	}
	if budget2.Used() != 0 {
		t.Fatalf("未回报 usage 不得记账，得到 %d", budget2.Used())
	}
}
