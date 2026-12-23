// archify_format.go —— Archify IR 的 ID 清洗、排序、截断与单行化辅助（#230）。

package impactview

import (
	"fmt"
	"hash/fnv"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/oekit/pkg/stringx"

	"github.com/yi-nology/argus/internal/domain"
)

func archifySanitizeID(raw string, used map[string]int) string {
	var b strings.Builder
	for _, r := range raw {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_', r == '-':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	id := b.String()
	if id == "" {
		id = "node"
	}
	if id[0] < 'A' || (id[0] > 'Z' && id[0] < 'a') || id[0] > 'z' {
		id = "n_" + id
	}
	if utf8.RuneCountInString(id) > archifyMaxIDRunes {
		// id 只允许 [A-Za-z0-9_-]，不能带省略号；截断后拼 8 位指纹保唯一。
		id = string([]rune(id)[:archifyMaxIDRunes-9]) + "_" + archifyHash8(raw)
	}
	if used[id] == 0 {
		used[id] = 1
		return id
	}
	for n := 2; ; n++ {
		candidate := fmt.Sprintf("%s_%d", id, n)
		if used[candidate] == 0 {
			used[id] = n
			used[candidate] = 1
			return candidate
		}
	}
}

func archifyHash8(s string) string {
	h := fnv.New32a()
	_, _ = h.Write([]byte(s))
	return fmt.Sprintf("%08x", h.Sum32())
}

func archifySortFindings(in []domain.Finding) []domain.Finding {
	out := append([]domain.Finding(nil), in...)
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.File != b.File {
			return a.File < b.File
		}
		if a.Line != b.Line {
			return a.Line < b.Line
		}
		if a.Severity != b.Severity {
			return a.Severity < b.Severity
		}
		return a.Comment < b.Comment
	})
	return out
}

func archifyFindingLine(f domain.Finding) string {
	loc := f.File
	if loc == "" {
		loc = "(unknown)"
	}
	if f.Line > 0 {
		loc = fmt.Sprintf("%s:%d", loc, f.Line)
	}
	sev := f.Severity
	if sev == "" {
		sev = "info"
	}
	return fmt.Sprintf("%s [%s] %s", loc, sev, archifyOneLine(f.Comment))
}

func archifyCapItems(items []string) []string {
	if len(items) <= archifyMaxCardItems {
		return items
	}
	out := append([]string(nil), items[:archifyMaxCardItems-1]...)
	out = append(out, fmt.Sprintf("…（另 %d 条）", len(items)-(archifyMaxCardItems-1)))
	return out
}

// archifyMaxLabelWidthPx 自动布局组件标签宽度上限（8px 最小可读字号下按
// Archify 渲染器 cardTextWidth 估算）。Archify 自动布局把组件宽度封顶
// 256px、扣除内边距后标签可用约 237px；线上 49 字符路径标签需 ~240px 被
// 422 拒绝导致影响面页回落静态列表。留 17px 余量截断标签，完整路径仍在
// explanation 中。
const archifyMaxLabelWidthPx = 220

// archifyLabelWidthPx 复刻 Archify renderers/shared/text-fit.mjs cardTextWidth
// 在 8px 字号下的宽度估算（mono/proportional 取大者）：宽字符 1em、M/W 等
// 1em、大写 .75em、窄标点 .32em、其余 .61em。
func archifyLabelWidthPx(s string) float64 {
	mono, prop := 0.0, 0.0
	for _, r := range s {
		if r >= 0x2E80 { // CJK/全角宽字符（textUnits==2）
			mono++
			prop++
			continue
		}
		mono += 0.61
		switch {
		case r == 'M' || r == 'W' || r == 'm' || r == 'w' || r == '@' || r == '%':
			prop++
		case r >= 'A' && r <= 'Z':
			prop += 0.75
		case strings.ContainsRune("ilj' .,:!|", r):
			prop += 0.32
		default:
			prop += 0.61
		}
	}
	units := mono
	if prop > units {
		units = prop
	}
	if units < 1 {
		units = 1
	}
	return units * 8
}

// archifyFitLabel 先按 schema 上限截断 rune，再按宽度上限截断；保证自动
// 布局下标签不超过 Archify 的可读最小宽度校验。
func archifyFitLabel(s string, maxWidthPx float64) string {
	s = archifyTruncateRunes(s, archifyMaxLabelRunes)
	if maxWidthPx <= 0 || archifyLabelWidthPx(s) <= maxWidthPx {
		return s
	}
	r := []rune(s)
	for len(r) > 1 {
		r = r[:len(r)-1]
		cand := strings.TrimRight(string(r), " ") + "…"
		if archifyLabelWidthPx(cand) <= maxWidthPx {
			return cand
		}
	}
	return "…"
}

func archifyTruncateRunes(s string, max int) string {
	if max <= 0 {
		return ""
	}
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	if max == 1 {
		out, _ := stringx.TruncRunes(s, 1)
		return out
	}
	out, _ := stringx.TruncRunes(s, max-1)
	return out + "…"
}

func archifyOneLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}
