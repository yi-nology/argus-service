package plugin

import (
	"strings"
	"testing"

	"github.com/yi-nology/argus/internal/domain"
)

// TestAssessEvidenceStatusLineRange 行范围内容对账：片段落在 file:start-end
// 范围内任意代码行均通过（生产样本 round_manifest.go:16-46）。
func TestAssessEvidenceStatusLineRange(t *testing.T) {
	changed := []string{"internal/api/round_manifest.go"}
	lines := make([]string, 46)
	for i := range lines {
		lines[i] = "// filler"
	}
	lines[0] = "package api"
	lines[15] = "type manifestCandidate struct {"
	lines[20] = "const isCustom = !!(rainbow || candidate?.custom_logo || candidate?.base_site_image)"
	lines[45] = "}"
	r := &fakeReader{files: map[string][]string{"internal/api/round_manifest.go": lines}, sha: "abc123"}
	ev := "internal/api/round_manifest.go:16-46 manifestCandidate 结构没有 custom_logo 字段"
	// 片段来自范围内第 21 行（非起始行 16）→ 应 verified
	st, _, note := assessEvidenceStatus(ev, changed, nil, r,
		evidenceContent{Snippet: "const isCustom = !!(rainbow || candidate?.custom_logo || candidate?.base_site_image)"}, nil)
	if st != domain.EvidenceVerified {
		t.Fatalf("范围片段对账应 verified, got %q note=%q", st, note)
	}
	// 片段真实在范围内但非起始行，且无内容期望 → structurally_valid（非空/非注释范围内有代码）
	st2, _, _ := assessEvidenceStatus(ev, changed, nil, r, evidenceContent{}, nil)
	if st2 != domain.EvidenceStructuralValid {
		t.Fatalf("范围内有代码应 structural_valid, got %q", st2)
	}
	// 片段与范围内任何行都不符 → unverified + 原因
	st3, refs3, note3 := assessEvidenceStatus(ev, changed, nil, r,
		evidenceContent{Snippet: "os.RemoveAll(userInput)"}, nil)
	if st3 != domain.EvidenceUnverified || !strings.Contains(note3, "证据内容与引用行不符") {
		t.Fatalf("范围片段不符应 unverified+原因, got %q note=%q", st3, note3)
	}
	if len(refs3) != 1 || refs3[0].EndLine != 46 {
		t.Fatalf("引用范围终点应保留: %+v", refs3)
	}
	if !strings.Contains(note3, ":16-46") {
		t.Fatalf("警告标注应显示范围: %q", note3)
	}
	// 终点越界按文件尾收敛（起点合法）
	st4, _, _ := assessEvidenceStatus("internal/api/round_manifest.go:20-999 依据", changed, nil, r,
		evidenceContent{Snippet: "const isCustom"}, nil)
	if st4 != domain.EvidenceVerified {
		t.Fatalf("终点越界应收敛后对账 verified, got %q", st4)
	}
	// 范围全是注释行 → unverified
	commentOnly := make([]string, 20)
	for i := range commentOnly {
		commentOnly[i] = "// comment"
	}
	rc := &fakeReader{files: map[string][]string{"internal/api/round_manifest.go": commentOnly}, sha: "abc"}
	st5, _, note5 := assessEvidenceStatus("internal/api/round_manifest.go:2-5 依据", changed, nil, rc, evidenceContent{}, nil)
	if st5 != domain.EvidenceUnverified || !strings.Contains(note5, "注释行") {
		t.Fatalf("全注释范围应 unverified+原因, got %q note=%q", st5, note5)
	}
}
