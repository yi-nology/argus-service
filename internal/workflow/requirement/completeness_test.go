package requirement

import (
	"errors"
	"strings"
	"testing"

	"github.com/yi-nology/argus/internal/dispatch"
	"github.com/yi-nology/argus/internal/plugin"
)

func sel(name string, lock bool) dispatch.Selection {
	return dispatch.Selection{Reg: &dispatch.Registration{
		Manifest:       plugin.AgentManifest{Name: name},
		LockRepoConfig: lock,
		Enabled:        true,
	}}
}

func okOutcome(name string) dispatch.Outcome {
	return dispatch.Outcome{Name: name, Result: &plugin.Result{}}
}

func TestJudgeCompleteness_AllPass(t *testing.T) {
	task := plugin.Task{Diff: &plugin.DiffContext{Text: "x", Files: []plugin.DiffFile{{Path: "a.go", Included: true}}}}
	spec := &plugin.RequirementSpec{ACs: []plugin.AcceptanceCriterion{{ID: "AC-1", Text: "x"}}}
	report := &plugin.ComplianceReport{Checks: []plugin.ACCheck{{ID: "AC-1", Status: plugin.ACImplemented, Evidence: "a.go:1"}}}
	rep := JudgeCompleteness([]dispatch.Selection{sel("correctness", false)},
		[]dispatch.Outcome{okOutcome("correctness")}, nil, task, spec, report)
	if !rep.OK || len(rep.Failures) != 0 {
		t.Fatalf("应全部通过: %+v", rep)
	}
	if rep.DegradedNotes() != nil {
		t.Fatal("通过时不应有注记")
	}
}

func TestJudgeCompleteness_DiffTruncated(t *testing.T) {
	task := plugin.Task{Diff: &plugin.DiffContext{Text: "x", Truncated: true}}
	rep := JudgeCompleteness(nil, nil, nil, task, nil, nil)
	if rep.OK {
		t.Fatal("截断应判不过")
	}
	found := false
	for _, it := range rep.Items {
		if it.Check == plugin.CheckDiffTruncated && !it.OK {
			found = true
		}
	}
	if !found {
		t.Fatalf("缺 diff_truncated 失败项: %+v", rep.Items)
	}
}

// #239 分片补审覆盖全部未审文件后 diff_truncated 应判通过（不再 R5.C 降级）。
func TestJudgeCompleteness_DiffTruncatedFullyCoveredByShards(t *testing.T) {
	task := plugin.Task{Diff: &plugin.DiffContext{
		Text:       "x",
		Truncated:  true,
		Unreviewed: []string{"a.go", "b.go"},
		Omitted:    []plugin.DiffChunk{{Path: "a.go", Text: "a"}, {Path: "b.go", Text: "b"}},
	}}
	rep := JudgeCompleteness(nil, nil, nil, task, nil, nil, CompletenessOptions{
		DiffShardCovered: map[string]bool{"a.go": true, "b.go": true},
	})
	if !rep.OK {
		t.Fatalf("分片全覆盖后应通过完备性: %+v", rep)
	}
	for _, it := range rep.Items {
		if it.Check == plugin.CheckDiffTruncated && !it.OK {
			t.Fatalf("全覆盖不应判 diff_truncated 失败: %+v", it)
		}
	}
}

// #239 分片只覆盖部分文件：仍判失败且失败项点出剩余未审文件。
func TestJudgeCompleteness_DiffTruncatedPartiallyCoveredByShards(t *testing.T) {
	task := plugin.Task{Diff: &plugin.DiffContext{
		Text:       "x",
		Truncated:  true,
		Unreviewed: []string{"a.go", "b.go"},
		Omitted:    []plugin.DiffChunk{{Path: "a.go", Text: "a"}, {Path: "b.go", Text: "b"}},
	}}
	rep := JudgeCompleteness(nil, nil, nil, task, nil, nil, CompletenessOptions{
		DiffShardCovered: map[string]bool{"a.go": true},
	})
	if rep.OK {
		t.Fatal("仍有未覆盖文件应判不过")
	}
	text := strings.Join(rep.Failures, "\n")
	if !strings.Contains(text, "b.go") {
		t.Fatalf("失败项应列出剩余未审文件 b.go: %s", text)
	}
}

// #239 文件内容被腰斩（PartialTruncated）不可被分片补审覆盖，仍判失败。
func TestJudgeCompleteness_PartialTruncationNotCoveredByShards(t *testing.T) {
	task := plugin.Task{Diff: &plugin.DiffContext{
		Text:             "x",
		Truncated:        true,
		PartialTruncated: true,
		Unreviewed:       []string{"a.go"},
	}}
	rep := JudgeCompleteness(nil, nil, nil, task, nil, nil, CompletenessOptions{
		DiffShardCovered: map[string]bool{"a.go": true},
	})
	if rep.OK {
		t.Fatal("文件内容截断不可被分片补审覆盖，应判不过")
	}
}

// #322 回归：分片补审内单文件超上限被截断，CoveredByShards 不得算已覆盖，
// 完备性门仍判 diff_truncated 失败并点出该文件。
func TestJudgeCompleteness_DiffTruncatedShardFileTruncatedNotCovered(t *testing.T) {
	omitted := []plugin.DiffChunk{
		{Path: "a.go", Text: "a"},
		{Path: "huge.go", Text: strings.Repeat("z", 500)},
	}
	shards := plugin.BuildDiffShards(omitted, 200)
	task := plugin.Task{Diff: &plugin.DiffContext{
		Text:       "x",
		Truncated:  true,
		Unreviewed: []string{"a.go", "huge.go"},
		Omitted:    omitted,
	}}
	rep := JudgeCompleteness(nil, nil, nil, task, nil, nil, CompletenessOptions{
		DiffShardCovered: plugin.CoveredByShards(shards),
	})
	if rep.OK {
		t.Fatal("分片内截断文件不得算已覆盖，应判不过")
	}
	if text := strings.Join(rep.Failures, "\n"); !strings.Contains(text, "huge.go") {
		t.Fatalf("失败项应点出截断文件: %s", text)
	}
}

func TestJudgeCompleteness_PluginsMissing(t *testing.T) {
	task := plugin.Task{}
	outcomes := []dispatch.Outcome{
		okOutcome("correctness"),
		{Name: "security", Err: errBoom()}, // 执行失败
		{Name: "ocr", SkippedReason: "熔断中（连续失败，5m0s 冷却后自动探测恢复）"}, // 熔断
	}
	sel := []dispatch.Selection{sel("correctness", false), sel("security", true), sel("ocr", false)}
	rep := JudgeCompleteness(sel, outcomes, []string{"heavy-expert"}, task, nil, nil)
	if rep.OK {
		t.Fatal("插件缺失应判不过")
	}
	text := strings.Join(rep.Failures, "\n")
	for _, want := range []string{"security（执行失败：boom）", "ocr（熔断中", "heavy-expert（token 预算裁剪）"} {
		if !strings.Contains(text, want) {
			t.Fatalf("失败项缺 %q: %s", want, text)
		}
	}
	if !strings.Contains(text, "lockRepoConfig 锁定插件未产出：security") {
		t.Fatalf("锁定插件缺失应单列: %s", text)
	}
}

// 插件失败必须给出根因摘要（超时/错误文本），不能只写“执行失败”让用户无从判断。
func TestJudgeCompleteness_PluginsMissingCause(t *testing.T) {
	outcomes := []dispatch.Outcome{{
		Name: "ocr",
		Err:  plugin.NewExecutionError(plugin.StatusTimeout, errors.New("context deadline exceeded")),
	}}
	rep := JudgeCompleteness([]dispatch.Selection{sel("ocr", false)}, outcomes, nil, plugin.Task{}, nil, nil)
	text := strings.Join(rep.Failures, "\n")
	if !strings.Contains(text, "ocr（超时：context deadline exceeded）") {
		t.Fatalf("失败项应含超时根因: %s", text)
	}
}

func TestJudgeCompleteness_ACUncovered(t *testing.T) {
	task := plugin.Task{}
	spec := &plugin.RequirementSpec{ACs: []plugin.AcceptanceCriterion{
		{ID: "AC-1"}, {ID: "AC-2"}, {ID: "AC-3"},
	}}
	report := &plugin.ComplianceReport{Checks: []plugin.ACCheck{
		{ID: "AC-1", Status: plugin.ACImplemented, Evidence: "a.go:1"},
	}}
	// R3 只判了 AC-1 → AC-2/AC-3 未覆盖
	rep := JudgeCompleteness(nil, []dispatch.Outcome{okOutcome("correctness")}, nil, task, spec, report)
	if rep.OK {
		t.Fatal("AC 漏判应判不过")
	}
	if !strings.Contains(strings.Join(rep.Failures, "\n"), "AC-2、AC-3") {
		t.Fatalf("应列出未覆盖 AC: %+v", rep.Failures)
	}
}

func TestJudgeCompleteness_UnverifiableRatio(t *testing.T) {
	task := plugin.Task{}
	spec := &plugin.RequirementSpec{ACs: []plugin.AcceptanceCriterion{{ID: "AC-1"}, {ID: "AC-2"}}}
	mkReport := func(s1, s2 string) *plugin.ComplianceReport {
		return &plugin.ComplianceReport{Checks: []plugin.ACCheck{
			{ID: "AC-1", Status: s1}, {ID: "AC-2", Status: s2},
		}}
	}
	if rep := JudgeCompleteness(nil, []dispatch.Outcome{okOutcome("x")}, nil, task, spec,
		mkReport(plugin.ACUnverifiable, plugin.ACImplemented)); !rep.OK {
		t.Fatalf("1/2 unverifiable 不应触发: %+v", rep.Failures)
	}
	if rep := JudgeCompleteness(nil, []dispatch.Outcome{okOutcome("x")}, nil, task, spec,
		mkReport(plugin.ACUnverifiable, plugin.ACUnverifiable)); rep.OK {
		t.Fatal("2/2 unverifiable 应触发")
	}
}

func TestJudgeCompleteness_ReviewerDegraded(t *testing.T) {
	task := plugin.Task{}
	degraded := okOutcome("correctness")
	degraded.Result.Notes = plugin.DegradationMarker + " ReAct 执行失败，已降级为单轮审查"
	rep := JudgeCompleteness(nil, []dispatch.Outcome{degraded}, nil, task, nil, nil)
	if rep.OK {
		t.Fatal("reviewer 自报降级应判不过")
	}
	if !strings.Contains(strings.Join(rep.Failures, "\n"), "correctness") {
		t.Fatalf("应点名降级插件: %+v", rep.Failures)
	}
}

type boomErr struct{}

func (boomErr) Error() string { return "boom" }

func errBoom() error { return boomErr{} }

func TestJudgeCompleteness_ExecutionPartial(t *testing.T) {
	outcomes := []dispatch.Outcome{
		{Name: "correctness", Result: &plugin.Result{Status: plugin.StatusPartial}},
		{Name: "security", Result: &plugin.Result{Status: plugin.StatusUncertain}},
	}
	rep := JudgeCompleteness(nil, outcomes, nil, plugin.Task{}, nil, nil)
	item := findItem(t, rep, plugin.CheckExecutionPartial)
	if item.OK {
		t.Fatal("partial/uncertain 应判 execution_partial 失败")
	}
	if !strings.Contains(item.Detail, "correctness(partial)") || !strings.Contains(item.Detail, "security(uncertain)") {
		t.Fatalf("detail 未点名插件与状态：%q", item.Detail)
	}
}

func TestJudgeCompleteness_CoverageGap(t *testing.T) {
	outcomes := []dispatch.Outcome{
		{Name: "correctness", Result: &plugin.Result{Coverage: &plugin.Coverage{FilesTotal: 12, FilesReviewed: 8}}},
		{Name: "security", Result: &plugin.Result{Coverage: &plugin.Coverage{FilesTotal: 1, FilesReviewed: 1, Truncated: true}}},
	}
	rep := JudgeCompleteness(nil, outcomes, nil, plugin.Task{}, nil, nil)
	item := findItem(t, rep, plugin.CheckCoverageGap)
	if item.OK {
		t.Fatal("覆盖缺口应判 coverage_gap 失败")
	}
	if !strings.Contains(item.Detail, "8/12 文件") || !strings.Contains(item.Detail, "截断") {
		t.Fatalf("detail 未体现覆盖缺口：%q", item.Detail)
	}
}

func TestJudgeCompleteness_CompletedFullCoveragePasses(t *testing.T) {
	outcomes := []dispatch.Outcome{
		{Name: "correctness", Result: &plugin.Result{
			Status:   plugin.StatusCompleted,
			Coverage: &plugin.Coverage{FilesTotal: 3, FilesReviewed: 3},
		}},
	}
	rep := JudgeCompleteness(nil, outcomes, nil, plugin.Task{}, nil, nil)
	for _, check := range []string{plugin.CheckExecutionPartial, plugin.CheckCoverageGap} {
		if item := findItem(t, rep, check); !item.OK {
			t.Fatalf("%s 应通过：%+v", check, item)
		}
	}
}

func findItem(t *testing.T, rep *plugin.CompletenessReport, check string) plugin.CompletenessItem {
	t.Helper()
	for _, it := range rep.Items {
		if it.Check == check {
			return it
		}
	}
	t.Fatalf("缺 %s 检查项：%+v", check, rep.Items)
	return plugin.CompletenessItem{}
}

func TestCoverageNotes(t *testing.T) {
	outcomes := []dispatch.Outcome{
		{Name: "b", Result: &plugin.Result{Coverage: &plugin.Coverage{
			FilesTotal: 12, FilesReviewed: 10, FilesSkipped: []string{"x", "y"},
		}}},
		{Name: "a", Result: &plugin.Result{Coverage: &plugin.Coverage{
			FilesTotal: 1, FilesReviewed: 1, Truncated: true,
		}}},
		{Name: "c", Result: &plugin.Result{}},
	}
	got := coverageNotes(outcomes)
	want := []string{"a：覆盖 1/1 文件（截断）", "b：覆盖 10/12 文件（跳过 2）"}
	if len(got) != len(want) {
		t.Fatalf("coverageNotes=%v，期望 %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("coverageNotes[%d]=%q，期望 %q", i, got[i], want[i])
		}
	}
}
