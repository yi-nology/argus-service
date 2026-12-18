// bestofn_harness_test.go —— best-of-N 聚合的覆盖/用量/envelope 一致性（V13-c）。
package dispatch

import (
	"strings"
	"testing"

	"github.com/yi-nology/argus/internal/plugin"
)

// best-of-N 聚合不能丢 Coverage/Usage；envelope 产物必须采样间一致。
func TestAggregateSamplesCoverageUsageEnvelope(t *testing.T) {
	results := []plugin.Result{
		{Coverage: &plugin.Coverage{FilesTotal: 2, FilesReviewed: 2},
			Usage: &plugin.HarnessUsage{Reported: true, InputTokens: 10, OutputTokens: 5}},
		{Coverage: &plugin.Coverage{FilesTotal: 2, FilesReviewed: 1, FilesSkipped: []string{"b.go"}},
			Usage: &plugin.HarnessUsage{Reported: true, InputTokens: 4, OutputTokens: 2}},
	}
	out := aggregateSamples(2, 2, results, nil)
	if out.Coverage == nil || out.Coverage.FilesTotal != 2 || out.Coverage.FilesReviewed != 1 ||
		len(out.Coverage.FilesSkipped) != 1 || out.Coverage.FilesSkipped[0] != "b.go" {
		t.Fatalf("覆盖聚合失真：%+v", out.Coverage)
	}
	if out.Usage == nil || out.Usage.InputTokens != 14 || out.Usage.OutputTokens != 7 {
		t.Fatalf("用量聚合失真：%+v", out.Usage)
	}
	if got := aggregateSamples(2, 2, []plugin.Result{
		{Coverage: &plugin.Coverage{}}, {},
	}, nil); got.Coverage != nil {
		t.Fatalf("任一采样缺覆盖应返回 nil：%+v", got.Coverage)
	}

	specA := plugin.Result{Artifact: map[string]string{plugin.ArtifactRequirementSpec: `{"acceptance_criteria":[{"id":"AC-1","text":"登录"}]}`}}
	specB := plugin.Result{Artifact: map[string]string{plugin.ArtifactRequirementSpec: `{"acceptance_criteria":[{"id":"AC-2","text":"登录"}]}`}}
	mismatch := aggregateSamples(2, 2, []plugin.Result{specA, specB}, nil)
	if _, ok := mismatch.Artifact[plugin.ArtifactRequirementSpec]; ok {
		t.Fatal("envelope 不一致应剔除产物")
	}
	if !strings.Contains(mismatch.Notes, "不一致") {
		t.Fatalf("应注明 envelope 不一致：%q", mismatch.Notes)
	}
	same := aggregateSamples(2, 2, []plugin.Result{specA, specA}, nil)
	if same.Artifact[plugin.ArtifactRequirementSpec] == "" {
		t.Fatalf("一致产物应保留：%+v", same.Artifact)
	}
	// JSON 排版不同但语义一致：保留（不按字符串比较）。
	pretty := plugin.Result{Artifact: map[string]string{plugin.ArtifactRequirementSpec: `{ "acceptance_criteria": [ {"id":"AC-1", "text":" 登录 "} ] }`}}
	if got := aggregateSamples(2, 2, []plugin.Result{specA, pretty}, nil); got.Artifact[plugin.ArtifactRequirementSpec] == "" {
		t.Fatalf("语义一致应保留：%+v", got.Artifact)
	}
	// 全部采样都未提供 envelope：不产生噪声注记。
	absent := aggregateSamples(2, 2, []plugin.Result{{}, {}}, nil)
	if strings.Contains(absent.Notes, "不一致") {
		t.Fatalf("未提供 envelope 不应报不一致：%q", absent.Notes)
	}
}

// envelope 一致性：compliance_report 按 id→status 比较（evidence 差异忽略）。
func TestAggregateSamplesEnvelopeCompliance(t *testing.T) {
	reportA := `{"checks":[{"id":"AC-1","status":"implemented","evidence":"a.go:1"}]}`
	reportSame := `{"checks":[{"id":"AC-1","status":"implemented","evidence":"b.go:9"}]}`
	reportDiff := `{"checks":[{"id":"AC-1","status":"missing"}]}`
	mk := func(raw string) plugin.Result {
		return plugin.Result{Artifact: map[string]string{plugin.ArtifactComplianceReport: raw}}
	}
	keep := aggregateSamples(2, 2, []plugin.Result{mk(reportA), mk(reportSame)}, nil)
	if keep.Artifact[plugin.ArtifactComplianceReport] == "" {
		t.Fatalf("语义一致应保留：%+v", keep.Artifact)
	}
	drop := aggregateSamples(2, 2, []plugin.Result{mk(reportA), mk(reportDiff)}, nil)
	if _, ok := drop.Artifact[plugin.ArtifactComplianceReport]; ok {
		t.Fatal("状态不一致应剔除")
	}
	if !strings.Contains(drop.Notes, "不一致") {
		t.Fatalf("应注明不一致：%q", drop.Notes)
	}
}

// #248：envelope 共识比较必须覆盖 scope_creep / ambiguous（不能只比 checks/ACs）。
func TestAggregateSamplesEnvelopeScopeCreepAndAmbiguous(t *testing.T) {
	mkSpec := func(ambiguous string) plugin.Result {
		return plugin.Result{Artifact: map[string]string{
			plugin.ArtifactRequirementSpec: `{"acceptance_criteria":[{"id":"AC-1","text":"登录"}],"ambiguous":` + ambiguous + `}`,
		}}
	}
	// ambiguous 不一致 → 剔除产物
	dropAmb := aggregateSamples(2, 2, []plugin.Result{mkSpec(`["补充分页参数"]`), mkSpec(`["补充分页参数","导出格式未定义"]`)}, nil)
	if _, ok := dropAmb.Artifact[plugin.ArtifactRequirementSpec]; ok {
		t.Fatal("ambiguous 不一致应剔除 requirement_spec")
	}
	if !strings.Contains(dropAmb.Notes, plugin.ArtifactRequirementSpec) || !strings.Contains(dropAmb.Notes, "不一致") {
		t.Fatalf("应注明 requirement_spec 不一致: %q", dropAmb.Notes)
	}
	// 顺序/空白差异但语义一致 → 保留；全部空 → 一致
	keepAmb := aggregateSamples(2, 2, []plugin.Result{mkSpec(`["b","a"]`), mkSpec(`[" a ","b"]`)}, nil)
	if keepAmb.Artifact[plugin.ArtifactRequirementSpec] == "" {
		t.Fatal("ambiguous 语义一致应保留")
	}
	sameEmpty := aggregateSamples(2, 2, []plugin.Result{mkSpec(`[]`), mkSpec(`["  "]`)}, nil)
	if sameEmpty.Artifact[plugin.ArtifactRequirementSpec] == "" {
		t.Fatal("ambiguous 同为空集应视为一致")
	}

	mkRep := func(scope string) plugin.Result {
		return plugin.Result{Artifact: map[string]string{
			plugin.ArtifactComplianceReport: `{"checks":[{"id":"AC-1","status":"implemented"}],"scope_creep":` + scope + `}`,
		}}
	}
	dropCreep := aggregateSamples(2, 2, []plugin.Result{
		mkRep(`[{"file":"a.go","note":"顺手重构"}]`),
		mkRep(`[{"file":"b.go","note":"额外改动"}]`),
	}, nil)
	if _, ok := dropCreep.Artifact[plugin.ArtifactComplianceReport]; ok {
		t.Fatal("scope_creep 不一致应剔除 compliance_report")
	}
	if !strings.Contains(dropCreep.Notes, plugin.ArtifactComplianceReport) {
		t.Fatalf("应注明 compliance_report 不一致: %q", dropCreep.Notes)
	}
	keepCreep := aggregateSamples(2, 2, []plugin.Result{
		mkRep(`[{"file":"a.go","note":"顺手 重构"},{"file":"b.go","note":"额外改动"}]`),
		mkRep(`[{"file":"b.go","note":"额外改动"},{"file":"a.go","note":" 顺手 重构 "}]`),
	}, nil)
	if keepCreep.Artifact[plugin.ArtifactComplianceReport] == "" {
		t.Fatal("scope_creep 语义一致（顺序/空白差异）应保留")
	}
}
