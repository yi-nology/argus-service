package plugin

// #324 多引用单条内容对账失败回归（从 evidence_content_test.go 拆出，守 400 行阈值）。

import (
	"strings"
	"testing"

	"github.com/yi-nology/argus/internal/domain"
)

// TestAssessEvidenceStatusMultiRefForgedNotVerified #324 回归：多引用单条伪造
// 不得仍判 E3 verified——伪造 ref 须降级 unverified 并在标注里点名。
func TestAssessEvidenceStatusMultiRefForgedNotVerified(t *testing.T) {
	changed := []string{"src/foo.go", "src/bar.go"}
	r := &fakeReader{
		files: map[string][]string{
			"src/foo.go": {"package foo", "func A() {}"},
			"src/bar.go": {"package bar", "func B() {}"},
		},
		sha: "abc123",
	}
	st, _, note := assessEvidenceStatus("src/foo.go:2 与 src/bar.go:2 相关", changed, nil, r,
		evidenceContent{Snippet: "func A() {}"}, nil)
	if st != domain.EvidenceUnverified {
		t.Fatalf("多引用单条伪造不得判 verified: got %q", st)
	}
	if !strings.Contains(note, "src/bar.go:2") || !strings.Contains(note, "证据内容与引用行不符") {
		t.Fatalf("标注应点出伪造引用与原因: %q", note)
	}
}
