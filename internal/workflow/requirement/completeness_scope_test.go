package requirement

import (
	"strings"
	"testing"

	"github.com/yi-nology/argus/internal/dispatch"
	"github.com/yi-nology/argus/internal/plugin"
)

func hasCompletenessCheck(rep *plugin.CompletenessReport, check string) bool {
	for _, it := range rep.Items {
		if it.Check == check {
			return true
		}
	}
	return false
}

// 自报 10/10 但 Argus 范围只有 2 个文件：覆盖不能自洽即通过。
func TestJudgeCompletenessReconcilesCoverageScope(t *testing.T) {
	scope := &plugin.ReviewScope{Required: []plugin.FileRef{{Path: "a.go"}, {Path: "b.go"}}}
	outcomes := []dispatch.Outcome{{Name: "harness", Result: &plugin.Result{
		Status:   plugin.StatusCompleted,
		Coverage: &plugin.Coverage{FilesTotal: 10, FilesReviewed: 10},
	}}}
	rep := JudgeCompleteness(nil, outcomes, nil, plugin.Task{}, nil, nil,
		CompletenessOptions{RequireCoverage: true, Scope: scope})
	if rep.OK || !hasCompletenessCheck(rep, plugin.CheckCoverageScope) {
		t.Fatalf("分母不一致应对账失败：%+v", rep)
	}
	if !strings.Contains(strings.Join(rep.Failures, "；"), "审查范围") {
		t.Fatalf("失败原因应可读：%+v", rep.Failures)
	}
}

// delegated 场景 Coverage=nil 单独判失败；native 存量保持不单独失败兼容。
func TestJudgeCompletenessNilCoveragePolicy(t *testing.T) {
	scope := &plugin.ReviewScope{Required: []plugin.FileRef{{Path: "a.go"}}}
	outcomes := []dispatch.Outcome{{Name: "harness", Result: &plugin.Result{Status: plugin.StatusCompleted}}}
	rep := JudgeCompleteness(nil, outcomes, nil, plugin.Task{}, nil, nil,
		CompletenessOptions{RequireCoverage: true, Scope: scope})
	if rep.OK || !hasCompletenessCheck(rep, plugin.CheckCoverageScope) {
		t.Fatalf("RequireCoverage 时 nil coverage 应失败：%+v", rep)
	}
	legacy := JudgeCompleteness(nil, outcomes, nil, plugin.Task{}, nil, nil)
	if !legacy.OK {
		t.Fatalf("native 存量不应因 nil coverage 失败：%+v", legacy)
	}
	if hasCompletenessCheck(legacy, plugin.CheckCoverageScope) {
		t.Fatal("未启用 RequireCoverage 时不应产生 coverage_scope 检查项")
	}
}

// 合法覆盖证据应通过。
func TestJudgeCompletenessCoverageScopePass(t *testing.T) {
	scope := &plugin.ReviewScope{Required: []plugin.FileRef{{Path: "a.go"}, {Path: "b.go"}}}
	outcomes := []dispatch.Outcome{{Name: "harness", Result: &plugin.Result{
		Status:   plugin.StatusCompleted,
		Coverage: &plugin.Coverage{FilesTotal: 2, FilesReviewed: 2},
	}}}
	rep := JudgeCompleteness(nil, outcomes, nil, plugin.Task{}, nil, nil,
		CompletenessOptions{RequireCoverage: true, Scope: scope})
	if !rep.OK {
		t.Fatalf("合法覆盖不应失败：%+v", rep.Failures)
	}
}
