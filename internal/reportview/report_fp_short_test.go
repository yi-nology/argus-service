package reportview

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/yi-nology/argus/internal/domain"
)

// TestRenderFindingItemShortFingerprint 短指纹/非 ASCII 指纹不得 panic 或劈裂
// UTF-8（此前直接 fp[:8] 在 <8 字节指纹上越界 panic）。
func TestRenderFindingItemShortFingerprint(t *testing.T) {
	cases := []struct {
		name string
		fp   string
		want string
	}{
		{"short", "abc", "（fp:abc）"},
		{"exact8", "12345678", "（fp:12345678）"},
		{"long", "1234567890abcdef", "（fp:12345678）"},
		{"multibyte", "指纹指纹指纹", "（fp:指纹指纹指纹）"},
		{"multibyte_long", "指纹指纹指纹指纹指纹", "（fp:指纹指纹指纹指纹）"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var b strings.Builder
			f := domain.Finding{FP: tc.fp, File: "a.go", Line: 3, Severity: "high", Comment: "x"}
			renderFindingItem(&b, Report{}, f)
			out := b.String()
			if !utf8.ValidString(out) {
				t.Fatalf("渲染输出非法 UTF-8: %q", out)
			}
			if !strings.Contains(out, tc.want) {
				t.Fatalf("渲染缺少 %q:\n%s", tc.want, out)
			}
		})
	}
	// 超过 8 个 rune 的多字节指纹应按 rune 截到 8 个。
	if got := shortFingerprint("一二三四五六七八九十"); got != "一二三四五六七八" {
		t.Fatalf("shortFingerprint 多字节截断 = %q", got)
	}
}
