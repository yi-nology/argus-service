package dispatch

import (
	"context"
	"testing"
	"time"

	"github.com/oekit/logx"

	"github.com/yi-nology/argus/internal/domain"
	"github.com/yi-nology/argus/internal/plugin"
)

func TestMergePreservesLaterOptionalFields(t *testing.T) {
	m := NewMerger(nil, logx.Nop())
	mf, err := m.Merge(context.Background(), regretTestPR(), "t-opt",
		[]Outcome{{Name: "correctness", Result: &plugin.Result{Findings: []domain.Finding{
			{File: "a.go", Line: 10, Severity: plugin.SeverityMedium, Comment: "参数未校验"},
			{File: "a.go", Line: 10, Severity: plugin.SeverityHigh, Comment: "入参长度未检查",
				SuggestedFix: "if len(arg) < 10 { return }", Confidence: 0.9,
				Evidence: "a.go:10 入参长度未检查", EvidenceSnippet: "if len(arg) < 10 {",
				EvidenceSHA256: "sha", Chain: "改动侧 a.go:10", Verified: true},
		}}}},
		time.Now(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(mf.Findings) != 1 {
		t.Fatalf("应按位置合并为 1 条: %+v", mf.Findings)
	}
	f := mf.Findings[0]
	if f.Confidence != 0.9 || f.Evidence != "a.go:10 入参长度未检查" || f.EvidenceSnippet != "if len(arg) < 10 {" ||
		f.EvidenceSHA256 != "sha" || f.Chain != "改动侧 a.go:10" || !f.Verified {
		t.Fatalf("同位置合并丢失后到可选字段: %+v", f)
	}
}
