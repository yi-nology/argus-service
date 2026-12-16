package reporttmpl

import "testing"

func TestSmellChecklistAndContains(t *testing.T) {
	if len(SmellChecklistItems) != 12 {
		t.Fatalf("坏味词表应为 12 类，实得 %d", len(SmellChecklistItems))
	}
	seen := map[string]bool{}
	for _, it := range SmellChecklistItems {
		if it == "" || seen[it] {
			t.Fatalf("坏味词表存在空项或重复项: %q", it)
		}
		seen[it] = true
	}
	if !ContainsSmellCheckpoint(SmellChecklistSection) {
		t.Fatal("注入段应覆盖完整 12 类坏味")
	}
	if ContainsSmellCheckpoint("") {
		t.Fatal("空串不应判为覆盖词表")
	}
	if ContainsSmellCheckpoint("仅含 魔法值 一项") {
		t.Fatal("缺项串不应判为覆盖词表")
	}
	if !contains("abc", "b") || contains("abc", "z") || contains("a", "abcd") {
		t.Fatal("contains 边界语义不符")
	}
}
