package evalq_test

import (
	"errors"
	"testing"

	"github.com/yi-nology/argus/internal/evalq"
)

// TestVerdictOnlyScoring verdict-only 用例只评裁决：不产生 finding TP/FN/FP/
// Unlabeled、不计 Clean 基线；finding 级指标只消费带真实 Finding.Kind 金标准的用例。
func TestVerdictOnlyScoring(t *testing.T) {
	golden := evalq.Case{
		ID: "g-1", Language: "golden", Label: evalq.LabelStandard, Diff: "+x",
		VerdictOnly: true,
		Expect:      evalq.Expectation{Verdict: evalq.VerdictRequestChanges},
	}
	out := evalq.Outcome{Verdict: evalq.VerdictRequestChanges, Findings: []evalq.Finding{
		{File: "main.go", Kind: "hardcoded-secret", Severity: "high"},
		{File: "a.go", Kind: "style-nit", Severity: "low"},
	}}
	res := evalq.ScoreResult(golden, out, nil)
	if !res.VerdictHit || !res.VerdictOnly || res.Clean {
		t.Fatalf("verdict-only 结果头不符: %+v", res)
	}
	if len(res.TPs) != 0 || len(res.FNs) != 0 || len(res.FPs) != 0 || len(res.Unlabeled) != 0 {
		t.Fatalf("verdict-only 不应产生 finding 级计数: %+v", res)
	}
	errRes := evalq.ScoreResult(golden, evalq.Outcome{}, errors.New("boom"))
	if errRes.VerdictHit || errRes.Clean || errRes.VerdictOnly != true || len(errRes.FNs) != 0 || len(errRes.FPs) != 0 {
		t.Fatalf("verdict-only 出错路径不应记 finding 漏检/误报: %+v", errRes)
	}

	// golden-only：finding 级指标全零，干净误报率为 0（不计入 clean 分母）。
	only := evalq.Score([]evalq.CaseResult{res})
	if only.Cases != 1 || only.VerdictHit != 1 || only.VerdictOnlyCases != 1 ||
		only.Confusion.TP != 0 || only.Confusion.FN != 0 || only.Confusion.FP != 0 ||
		only.Confusion.TN != 0 || only.Precision != 0 || only.Recall != 0 || only.CleanCaseFPRate != 0 {
		t.Fatalf("golden-only 指标应只含 verdict 口径: %+v", only)
	}

	// 混合：结构化 intel 用例用真实 Finding.Kind 命中 TP；golden 只贡献 verdict。
	intel := evalq.Case{
		ID: "i-1", Language: "intel", Label: evalq.LabelStandard, Diff: "+p",
		Expect: evalq.Expectation{
			Verdict:  evalq.VerdictRequestChanges,
			MustFind: []evalq.FindingExpect{{File: "main.go", Kind: "hardcoded-secret", Severity: "high"}},
		},
	}
	ires := evalq.ScoreResult(intel, out, nil)
	if len(ires.TPs) != 1 || len(ires.FNs) != 0 || ires.Clean {
		t.Fatalf("真实 kind 应命中 TP: %+v", ires)
	}
	mixed := evalq.Score([]evalq.CaseResult{res, ires})
	if mixed.Cases != 2 || mixed.VerdictHit != 2 || mixed.VerdictOnlyCases != 1 ||
		mixed.Confusion.TP != 1 || mixed.Confusion.FN != 0 || mixed.Confusion.FP != 0 ||
		mixed.Precision != 1 || mixed.Recall != 1 || mixed.F1 != 1 {
		t.Fatalf("混合指标不符（golden 不应制造 FN/FP）: %+v", mixed)
	}

	// 分严重度报表跳过 verdict-only 的实际上报，只统计真实 kind 用例。
	var high *evalq.SeverityReport
	for _, r := range evalq.ScoreSeverity([]evalq.Case{golden, intel}, []evalq.CaseResult{res, ires}) {
		if r.Severity == "high" {
			rr := r
			high = &rr
		}
	}
	if high == nil || high.Expected != 1 || high.TP != 1 || high.FN != 0 || high.Reported != 1 || high.FP != 0 {
		t.Fatalf("严重度报表应跳过 verdict-only: %+v", high)
	}
}

// TestValidateVerdictOnlyConstraints verdict-only 是「无 finding 金标准」显式声明：
// 必须 standard 标签且不得携带 must_find/must_not_find（fail-closed）。
func TestValidateVerdictOnlyConstraints(t *testing.T) {
	valid := evalq.Case{ID: "v-ok", Language: "golden", Label: evalq.LabelStandard, Diff: "+x",
		VerdictOnly: true, Expect: evalq.Expectation{Verdict: evalq.VerdictApprove}}
	if err := (&evalq.Dataset{Cases: []evalq.Case{valid}}).Validate(); err != nil {
		t.Fatalf("合法 verdict-only 应通过校验: %v", err)
	}
	withMust := valid
	withMust.ID = "v-must"
	withMust.Expect.MustFind = []evalq.FindingExpect{{Kind: "hardcoded-secret"}}
	if err := (&evalq.Dataset{Cases: []evalq.Case{withMust}}).Validate(); err == nil {
		t.Fatal("verdict-only 带 must_find 应被拒绝")
	}
	knownFP := valid
	knownFP.ID = "v-fp"
	knownFP.Label = evalq.LabelKnownFP
	if err := (&evalq.Dataset{Cases: []evalq.Case{knownFP}}).Validate(); err == nil {
		t.Fatal("verdict-only 非 standard 标签应被拒绝")
	}
}
