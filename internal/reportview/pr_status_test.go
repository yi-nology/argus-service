package reportview

import (
	"strings"
	"testing"

	"github.com/yi-nology/argus/internal/reporttmpl"
)

func TestPRStateLabel(t *testing.T) {
	cases := []struct {
		state string
		draft bool
		want  string
	}{
		{"", false, ""},
		{"opened", false, ""},
		{"OPENED", false, ""},
		{"bogus", false, ""},
		{"merged", false, "已合并（事后评审）"},
		{"closed", false, "已关闭（事后评审）"},
		{"opened", true, "草稿（Draft）"},
		{"merged", true, "已合并（事后评审） · 草稿（Draft）"},
	}
	for _, c := range cases {
		if got := PRStateLabel(c.state, c.draft); got != c.want {
			t.Errorf("PRStateLabel(%q,%v) = %q, want %q", c.state, c.draft, got, c.want)
		}
	}
}

func TestPRMergeNote(t *testing.T) {
	for _, benign := range []string{"", "mergeable", "clean", "can_be_merged", "checking", "unchecked", "unknown", "preparing", "not_open", "draft_status", "ci_still_running"} {
		if got := PRMergeNote(benign); got != "" {
			t.Errorf("良性状态 %q 不应渲染注记，got %q", benign, got)
		}
	}
	for _, conflict := range []string{"conflicting", "conflict", "dirty", "cannot_be_merged", "need_rebase", " Conflict "} {
		if got := PRMergeNote(conflict); !strings.Contains(got, "存在冲突") {
			t.Errorf("冲突状态 %q 应提示存在冲突，got %q", conflict, got)
		}
	}
	got := PRMergeNote("not_approved")
	if !strings.Contains(got, "not_approved") || !strings.Contains(got, "暂不可合入") {
		t.Fatalf("非良性状态应原样提示: %q", got)
	}
	// 不可信文本不回显原文（裸 HTML 标签不进报告）。
	evil := PRMergeNote("<script>alert(1)</script>")
	if strings.Contains(evil, "<script>") || !strings.Contains(evil, "暂不可合入") {
		t.Fatalf("不可信状态文本应降级为泛化提示: %q", evil)
	}
}

func TestPRStatusNote(t *testing.T) {
	if got := PRStatusNote("opened", "mergeable", false); got != "" {
		t.Fatalf("普通态应返回空串，got %q", got)
	}
	got := PRStatusNote("merged", "conflict", false)
	if !strings.Contains(got, "状态：已合并（事后评审）") || !strings.Contains(got, "存在冲突") {
		t.Fatalf("组合注记缺项: %q", got)
	}
}

// #217 报告零漂移与标注：opened 普通态三模板不出现新行；非普通态可见。
func TestRenderPRStatusNotes(t *testing.T) {
	base := Report{
		TaskID: "t-217", VerdictText: "✅ 通过",
		PRState: "opened", MergeStatus: "mergeable",
	}
	for _, tpl := range []string{"", reporttmpl.Analyst, reporttmpl.Minimal} {
		r := base
		r.Template = tpl
		out := Render(r)
		if strings.Contains(out, "状态：") || strings.Contains(out, "合并状态：") {
			t.Fatalf("模板 %q opened 普通态不应出现状态注记:\n%s", tpl, out)
		}
	}
	merged := base
	merged.PRState, merged.MergeStatus = "merged", "conflicting"
	for _, tpl := range []string{"", reporttmpl.Analyst, reporttmpl.Minimal} {
		r := merged
		r.Template = tpl
		out := Render(r)
		for _, want := range []string{"已合并（事后评审）", "存在冲突"} {
			if !strings.Contains(out, want) {
				t.Fatalf("模板 %q 已合并态缺 %q:\n%s", tpl, want, out)
			}
		}
	}
	draft := base
	draft.PRDraft = true
	if out := Render(draft); !strings.Contains(out, "草稿（Draft）") {
		t.Fatalf("草稿态应标注:\n%s", out)
	}
}
