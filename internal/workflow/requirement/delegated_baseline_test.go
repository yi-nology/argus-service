package requirement

import (
	"strings"
	"testing"

	"github.com/yi-nology/argus/internal/domain"
	"github.com/yi-nology/argus/internal/plugin"
)

func TestDelegatedModeByTaskKind(t *testing.T) {
	if got := delegatedMode(plugin.Task{Kind: domain.TaskKindRequirementCompliance}); got != DelegatedModeRequirement {
		t.Fatalf("requirement_compliance 应为 requirement_review，得到 %q", got)
	}
	if got := delegatedMode(plugin.Task{Kind: domain.TaskKindCodeReview}); got != DelegatedModeCodeReview {
		t.Fatalf("code_review 应为 code_review，得到 %q", got)
	}
}

func TestFreezeBaselineNormalizesIDs(t *testing.T) {
	base := freezeBaseline(&plugin.RequirementSpec{ACs: []plugin.AcceptanceCriterion{
		{ID: "", Text: "甲"},
		{ID: "AC-1", Text: "乙"},
		{ID: "AC-1", Text: "丙"},
	}})
	if base == nil || len(base.ACs) != 3 {
		t.Fatalf("基线 AC 数量失真：%+v", base)
	}
	seen := map[string]bool{}
	for _, ac := range base.ACs {
		if ac.ID == "" || seen[ac.ID] {
			t.Fatalf("ID 应补齐且唯一：%+v", base.ACs)
		}
		seen[ac.ID] = true
	}
	if base.ACs[1].Text != "乙" || base.ACs[2].Text != "丙" {
		t.Fatalf("文本不得改写：%+v", base.ACs)
	}
	if freezeBaseline(nil) != nil {
		t.Fatal("nil 输入应返回 nil")
	}
}

func TestBaselineFromTaskPrefersRequirementThenArtifact(t *testing.T) {
	task := plugin.Task{Requirement: &plugin.RequirementSpec{ACs: []plugin.AcceptanceCriterion{{ID: "R1", Text: "直接注入"}}}}
	if got := baselineFromTask(task); got == nil || got.ACs[0].ID != "R1" {
		t.Fatalf("应优先 task.Requirement：%+v", got)
	}
	task = plugin.Task{Artifacts: map[string]string{
		plugin.ArtifactRequirementSpec: `{"acceptance_criteria":[{"id":"ART-1","text":"检查点"}]}`,
	}}
	if got := baselineFromTask(task); got == nil || got.ACs[0].ID != "ART-1" {
		t.Fatalf("应回退 artifact 检查点：%+v", got)
	}
	if got := baselineFromTask(plugin.Task{}); got != nil {
		t.Fatalf("无基线应返回 nil：%+v", got)
	}
}

func baselineFixture() (*plugin.RequirementSpec, *plugin.RequirementSpec, *plugin.ComplianceReport) {
	base := &plugin.RequirementSpec{ACs: []plugin.AcceptanceCriterion{
		{ID: "AC-1", Text: "登录成功"},
		{ID: "AC-2", Text: "失败有提示"},
	}}
	spec := &plugin.RequirementSpec{ACs: []plugin.AcceptanceCriterion{
		{ID: "AC-1", Text: "登录成功"},
		{ID: "AC-2", Text: "失败有提示"},
	}}
	report := &plugin.ComplianceReport{Checks: []plugin.ACCheck{
		{ID: "AC-1", Status: plugin.ACImplemented, Evidence: "a.go:1"},
		{ID: "AC-2", Status: plugin.ACUnverifiable},
	}}
	return base, spec, report
}

func TestVerifyBaselineCoverage(t *testing.T) {
	base, spec, report := baselineFixture()
	if err := verifyBaselineCoverage(base, spec, report); err != nil {
		t.Fatalf("合法覆盖不应失败：%v", err)
	}
	cases := []struct {
		name   string
		mutate func()
		want   string
	}{
		{"漏基线 AC", func() { spec.ACs = spec.ACs[:1] }, "漏掉基线 AC"},
		{"改写文本", func() { spec.ACs[1].Text = "失败无需提示" }, "改写"},
		{"判定漏 AC", func() { report.Checks = report.Checks[:1] }, "未覆盖基线 AC"},
		{"spec 缺失", func() { spec = nil }, "未返回 requirement_spec"},
		{"report 缺失", func() { report = nil }, "未返回 compliance_report"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			b, s, r := baselineFixture()
			base, spec, report = b, s, r
			tc.mutate()
			err := verifyBaselineCoverage(base, spec, report)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("期望错误含 %q，得到 %v", tc.want, err)
			}
		})
	}
}

func TestVerifyBaselineCoverageRejectsEmptyAndDuplicateIDs(t *testing.T) {
	base := &plugin.RequirementSpec{ACs: []plugin.AcceptanceCriterion{{ID: "AC-1", Text: "x"}}}
	dup := &plugin.RequirementSpec{ACs: []plugin.AcceptanceCriterion{
		{ID: "AC-1", Text: "x"}, {ID: "AC-1", Text: "x"},
	}}
	report := &plugin.ComplianceReport{Checks: []plugin.ACCheck{{ID: "AC-1", Status: plugin.ACImplemented}}}
	if err := verifyBaselineCoverage(base, dup, report); err == nil {
		t.Fatal("spec ID 重复应失败")
	}
	dupReport := &plugin.ComplianceReport{Checks: []plugin.ACCheck{
		{ID: "AC-1"}, {ID: "AC-1"},
	}}
	if err := verifyBaselineCoverage(base, base, dupReport); err == nil {
		t.Fatal("report ID 重复应失败")
	}
	if err := verifyBaselineCoverage(nil, base, report); err == nil {
		t.Fatal("空基线应失败")
	}
}
