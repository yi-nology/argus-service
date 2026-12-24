// report_analyst_fields_test.go —— #308 回归：analyst 深度报告必须渲染已装配的
// finding 标注（验证/建议/采样/置信/fp/FixHint）与尾部互斥注记/A-B 对比。

package reportview

import (
	"strings"
	"testing"

	"github.com/yi-nology/argus/internal/dispatch"
	"github.com/yi-nology/argus/internal/domain"
	"github.com/yi-nology/argus/internal/plugin"
	"github.com/yi-nology/argus/internal/reporttmpl"
)

func TestRenderAnalystFindingAnnotationsAndFP(t *testing.T) {
	const fp = "abcdef1234567890"
	r := Report{
		TaskID: "t", Template: reporttmpl.Analyst, VerdictText: "⛔ 存在高危问题",
		FixHint: true,
		Findings: []domain.Finding{
			{File: "a.go", Line: 10, Severity: "critical", Comment: "空指针解引用",
				By: "correctness", FP: fp, Verified: true, Advisory: true, Samples: "2/3", Confidence: 0.4},
			{File: "b.go", Line: 20, Severity: "medium", Comment: "命名不一致",
				By: "style", FP: fp, Verified: true},
		},
	}
	out := Render(r)
	for _, want := range []string{
		"（✅ 沙箱验证通过）",
		"（建议，不阻断合入）",
		"（fp:abcdef12，修复：`@argus fix fp:abcdef12`）",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("analyst 报告缺 %q:\n%s", want, out)
		}
	}
	for _, f := range r.Findings {
		if ann := dispatch.SamplesAnnotation(f); ann != "" && !strings.Contains(out, ann) {
			t.Fatalf("analyst 报告缺采样标注 %q:\n%s", ann, out)
		}
		if ann := dispatch.ConfidenceAnnotation(f); ann != "" && !strings.Contains(out, ann) {
			t.Fatalf("analyst 报告缺置信标注 %q:\n%s", ann, out)
		}
	}
	// 风险链与坏味两组各带一份 fp/FixHint 注记。
	if n := strings.Count(out, "（fp:abcdef12，修复：`@argus fix fp:abcdef12`）"); n != 2 {
		t.Fatalf("两组 finding 应各有 fp 注记，got %d:\n%s", n, out)
	}

	// FixHint 关：只留 fp 短码，不出现 fix 入口。
	r.FixHint = false
	out = Render(r)
	if !strings.Contains(out, "（fp:abcdef12）") {
		t.Fatalf("FixHint 关应渲染 fp 短码:\n%s", out)
	}
	if strings.Contains(out, "@argus fix fp:") {
		t.Fatalf("FixHint 关不应出现修复入口:\n%s", out)
	}
}

func TestRenderAnalystTailMutexNotesAndABCompare(t *testing.T) {
	r := analystFixture()
	r.MutexNotes = []string{"ocr 与 vision 互斥：vision 让位"}
	r.ABCompare = &plugin.ABCompareReport{Groups: []plugin.ABGroupCompare{{
		Group: "ocr", Members: []string{"a", "b"},
		Exclusive: map[string]int{"a": 1, "b": 0}, Shared: 2,
	}}}
	out := Render(r)
	for _, want := range []string{
		"技能互斥注记",
		"ocr 与 vision 互斥：vision 让位",
		"⚖️ A/B 对比（ocr）：a 独有 1 · b 独有 0 · 共识 2",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("analyst 报告尾部缺 %q:\n%s", want, out)
		}
	}

	// N=0 零漂移：无互斥注记/无对比时不渲染对应段。
	base := Render(analystFixture())
	for _, bad := range []string{"技能互斥注记", "A/B 对比"} {
		if strings.Contains(base, bad) {
			t.Fatalf("N=0 应省略 %q:\n%s", bad, base)
		}
	}
}
