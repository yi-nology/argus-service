package dispatch

import (
	"strings"
	"testing"

	"github.com/oekit/logx"

	"github.com/yi-nology/argus/internal/domain"
	"github.com/yi-nology/argus/internal/plugin"
)

func TestAggregateSamples_MergesAdvisoryAsBlocking(t *testing.T) {
	mk := func(advisory bool) plugin.Result {
		return plugin.Result{Findings: []domain.Finding{{
			File: "a.go", Line: 10, Severity: plugin.SeverityHigh, Comment: "同一问题", Advisory: advisory,
		}}}
	}
	agg := aggregateSamples(2, 2, []plugin.Result{mk(true), mk(false)}, nil)
	if len(agg.Findings) != 1 || agg.Findings[0].Advisory {
		t.Fatalf("advisory 与 blocking 合并应取 blocking: %+v", agg.Findings)
	}
}

func TestAggregateSamplesEnvelopeIssueRefsConsensus(t *testing.T) {
	mk := func(refs string) plugin.Result {
		return plugin.Result{Artifact: map[string]string{
			plugin.ArtifactRequirementSpec: `{"issue_refs":` + refs + `,"acceptance_criteria":[{"id":"AC-1","text":"登录"}]}`,
		}}
	}
	drop := aggregateSamples(2, 2, []plugin.Result{mk(`["#1"]`), mk(`["#2"]`)}, nil)
	if _, ok := drop.Artifact[plugin.ArtifactRequirementSpec]; ok {
		t.Fatal("issue_refs 不一致应剔除 requirement_spec")
	}
	if !strings.Contains(drop.Notes, plugin.ArtifactRequirementSpec) {
		t.Fatalf("应注明 requirement_spec 不一致: %q", drop.Notes)
	}
	keep := aggregateSamples(2, 2, []plugin.Result{mk(`[" #2 ","#1"]`), mk(`["#1","#2"]`)}, nil)
	if keep.Artifact[plugin.ArtifactRequirementSpec] == "" {
		t.Fatal("issue_refs 语义一致应保留")
	}
}

func TestAggregateSamplesEnvelopeMissingArtifactOrderIndependent(t *testing.T) {
	withSpec := plugin.Result{Artifact: map[string]string{
		plugin.ArtifactRequirementSpec: `{"acceptance_criteria":[{"id":"AC-1","text":"登录"}]}`,
	}}
	without := plugin.Result{}
	for _, results := range [][]plugin.Result{{without, withSpec}, {withSpec, without}} {
		agg := aggregateSamples(2, 2, results, nil)
		if _, ok := agg.Artifact[plugin.ArtifactRequirementSpec]; ok {
			t.Fatal("任一采样缺 envelope 产物必须视为不一致并剔除（顺序无关）")
		}
		if !strings.Contains(agg.Notes, "不一致") {
			t.Fatalf("应注明不一致: %q", agg.Notes)
		}
	}
}

func TestAggregateSamplesEnvelopeNoteOrderDeterministic(t *testing.T) {
	mk := func(spec, report string) plugin.Result {
		return plugin.Result{Artifact: map[string]string{
			plugin.ArtifactRequirementSpec:  spec,
			plugin.ArtifactComplianceReport: report,
		}}
	}
	a := mk(`{"acceptance_criteria":[{"id":"AC-1","text":"a"}]}`, `{"checks":[{"id":"AC-1","status":"implemented"}]}`)
	b := mk(`{"acceptance_criteria":[{"id":"AC-2","text":"b"}]}`, `{"checks":[{"id":"AC-2","status":"missing"}]}`)
	agg := aggregateSamples(2, 2, []plugin.Result{a, b}, nil)
	ci := strings.Index(agg.Notes, plugin.ArtifactComplianceReport)
	si := strings.Index(agg.Notes, plugin.ArtifactRequirementSpec)
	if ci < 0 || si < 0 || ci > si {
		t.Fatalf("envelope 降级注记顺序应稳定（compliance_report 在前）: %q", agg.Notes)
	}
}

func TestMergerAnnotateCrossReview_ClearsStaleSummary(t *testing.T) {
	m := NewMerger(nil, logx.Nop())
	mf := &plugin.MergedFindings{Findings: []domain.Finding{
		{File: "a.go", Line: 10, Severity: "high", Comment: "仅 claude 报", By: "claude"},
	}}
	m.AnnotateCrossReview(mf, []string{"claude", "kimi"})
	if mf.CrossReview == "" {
		t.Fatal("首次应写交叉审查摘要")
	}
	mf.Findings[0].By = "claude,kimi"
	m.AnnotateCrossReview(mf, []string{"claude", "kimi"})
	if mf.CrossReview != "" {
		t.Fatalf("无分歧重算后应清空旧摘要: %q", mf.CrossReview)
	}
	if strings.Contains(mf.Findings[0].Comment, "交叉审查分歧") {
		t.Fatalf("幂等重算应剥离旧标注: %q", mf.Findings[0].Comment)
	}
}
