package requirement

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/yi-nology/argus/internal/plugin"
)

// #219 表驱动：URL / 跨仓 / Fixes 语法 / 误匹配（颜色值等）。
func TestExtractIssueRefsExtended(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want []string
	}{
		{"bare hash", "fix #123", []string{"123"}},
		{"fixes keyword", "Fixes: #88", []string{"88"}},
		{"closes without hash", "Closes: 77", []string{"77"}},
		{"resolves prefix", "Resolves #42", []string{"42"}},
		{"gitlab issue url", "Fixes https://gitlab.example.com/group/repo/-/issues/456", []string{"group/repo#456"}},
		{"github issue url", "see https://github.com/o/r/issues/42", []string{"o/r#42"}},
		{"gitlab nested group issue url", "https://gitlab.example.com/group/sub/repo/-/issues/9", []string{"group/sub/repo#9"}},
		{"gitlab non-dash issue url", "https://gitlab.example.com/group/repo/issues/7)", []string{"group/repo#7"}},
		{"github pull url ignored", "see https://github.com/o/r/pull/42", nil},
		{"gitlab merge request url ignored", "https://gitlab.example.com/group/repo/-/merge_requests/456", nil},
		{"gitlab merge request url (legacy) ignored", "https://gitlab.example.com/group/repo/merge_requests/456", nil},
		{"cross repo", "Closes owner/repo#77", []string{"owner/repo#77"}},
		{"color context rejected", "color: #123456", nil},
		{"quoted hex rejected", `fill="#aabbcc"`, nil},
		{"anchor rejected", "&#123;", nil},
		{"too long digits rejected", "#999999999", nil},
		{"dedupe order", "#5 then #3 and #5 again", []string{"5", "3"}},
		{"zero ignored", "#0 #12", []string{"12"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := extractIssueRefs(c.in)
			if !reflect.DeepEqual(got, c.want) {
				t.Fatalf("extractIssueRefs(%q) = %v, want %v", c.in, got, c.want)
			}
		})
	}
}

// #219 关联需求注入 analyst 综合段输入：有 Requirement 时含【关联需求】，
// 无 Requirement 时输入零漂移（不出现该段）。
func TestBuildAnalystInput_RelatedRequirement(t *testing.T) {
	task := plugin.Task{
		PR: plugin.PRContext{Body: "MR body"},
		Requirement: &plugin.RequirementSpec{
			Source:    "issue #123",
			IssueRefs: []string{"123"},
			ACs:       []plugin.AcceptanceCriterion{{ID: "AC-1", Text: "支持分页参数"}},
		},
	}
	out := buildAnalystInput(context.TODO(), task, nil, "")
	if !strings.Contains(out, "【关联需求】") || !strings.Contains(out, "支持分页参数") {
		t.Fatalf("analyst 输入缺关联需求段: %s", out)
	}
	noReq := buildAnalystInput(context.TODO(), plugin.Task{PR: plugin.PRContext{Body: "MR body"}}, nil, "")
	if strings.Contains(noReq, "【关联需求】") {
		t.Fatalf("无需求不应出现关联需求段: %s", noReq)
	}
}
