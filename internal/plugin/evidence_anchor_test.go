package plugin

import "testing"

// TestParseEvidenceRefs_LineAnchors 支持 #L12 / :L12 行号锚点（含范围）。
func TestParseEvidenceRefs_LineAnchors(t *testing.T) {
	refs := ParseEvidenceRefs("见 src/foo.go#L12 与 src/bar.go:L34，另见 src/baz.go#L56-L60")
	if len(refs) != 3 {
		t.Fatalf("应解析 3 条引用，got %d: %+v", len(refs), refs)
	}
	want := []EvidenceRef{{File: "src/foo.go", Line: 12}, {File: "src/bar.go", Line: 34}, {File: "src/baz.go", Line: 56, EndLine: 60}}
	for i, w := range want {
		if refs[i] != w {
			t.Fatalf("refs[%d]=%+v want %+v", i, refs[i], w)
		}
	}
}
