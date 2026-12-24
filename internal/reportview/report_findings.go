package reportview

import (
	"fmt"
	"strings"
	"unicode"

	"github.com/oagentkit/guardx/fence"
	"github.com/yi-nology/argus/internal/dispatch"
	"github.com/yi-nology/argus/internal/domain"
	"github.com/yi-nology/argus/internal/plugin"
)

// longFixLines 建议修复代码超过该行数时折叠进 details，避免大段代码撑爆评论区。
const longFixLines = 6

// renderFindings 代码审查意见节：高/中危直接展开，低危（LOW）在存在中高危或
// 条数 >= 2 时自动折叠进 details，减少非阻塞意见刷屏；同时去重已在正文中出现
// 的重复修复代码块，并折叠超长修复代码。
func renderFindings(b *strings.Builder, r Report) {
	b.WriteString("\n### 🔍 代码审查意见\n")
	var mainList, lowList []domain.Finding
	for _, f := range r.Findings {
		if strings.EqualFold(f.Severity, plugin.SeverityLow) {
			lowList = append(lowList, f)
		} else {
			mainList = append(mainList, f)
		}
	}
	for _, f := range mainList {
		renderFindingItem(b, r, f)
	}
	if len(lowList) == 0 {
		return
	}
	// 仅 1 条低危且无中高危时直接展示，不增加多余点击；其余情形折叠进 details。
	if len(mainList) == 0 && len(lowList) == 1 {
		renderFindingItem(b, r, lowList[0])
		return
	}
	fmt.Fprintf(b, "\n<details>\n<summary>💡 低危建议（%d 条，可选参考）</summary>\n\n", len(lowList))
	for _, f := range lowList {
		renderFindingItem(b, r, f)
	}
	b.WriteString("\n</details>\n")
}

func renderFindingItem(b *strings.Builder, r Report, f domain.Finding) {
	comment := findingComment(f)
	fmt.Fprintf(b, "- `%s:%d` **[%s]** %s — by %s%s\n",
		fence.EscapeUntrusted(f.File), f.Line, strings.ToUpper(f.Severity), comment,
		fence.EscapeUntrusted(findingBy(f)), findingFPNote(r, f))
	b.WriteString(evidenceLine(f, "  "))
	renderSuggestedFix(b, f)
}

// findingBy 意见署名（空回落 argus；标准/分析师模板共用）。
func findingBy(f domain.Finding) string {
	if f.By == "" {
		return "argus"
	}
	return f.By
}

// findingComment 评语 + 渲染层标注（best-of-N 采样/置信/沙箱验证/建议不阻断）。
// 标准与分析师模板共用，避免 analyst 漏渲染这些已装配字段（#308）。
func findingComment(f domain.Finding) string {
	comment := strings.ReplaceAll(strings.TrimSpace(fence.EscapeUntrusted(f.Comment)), "\n", "\n  ")
	if ann := dispatch.SamplesAnnotation(f); ann != "" {
		comment += ann
	}
	if ann := dispatch.ConfidenceAnnotation(f); ann != "" {
		comment += ann
	}
	if f.Verified {
		comment += "（✅ 沙箱验证通过）"
	}
	if f.Advisory {
		comment += "（建议，不阻断合入）"
	}
	return comment
}

// findingFPNote 指纹短码注记：/findings/suppress 可按 fp 直达（必须消费 merger
// 写定的入库指纹 f.FP）；FixHint 开时附 @argus fix 入口（标准/分析师模板共用，#308）。
func findingFPNote(r Report, f domain.Finding) string {
	fp := f.FP
	if fp == "" {
		fp = plugin.Fingerprint(f.File, f.Comment, f.Line)
	}
	fp = shortFingerprint(fp)
	if r.FixHint {
		return fmt.Sprintf("（fp:%s，修复：`@argus fix fp:%s`）", fp, fp)
	}
	return fmt.Sprintf("（fp:%s）", fp)
}

// shortFingerprint 指纹展示短码（前 8 rune）：直接 fp[:8] 在短指纹（历史/
// 异常数据）上会 panic，非 ASCII 指纹还会劈裂 UTF-8——按 rune 安全截断。
func shortFingerprint(fp string) string {
	rs := []rune(fp)
	if len(rs) <= 8 {
		return fp
	}
	return string(rs[:8])
}

func renderSuggestedFix(b *strings.Builder, f domain.Finding) {
	if strings.TrimSpace(f.SuggestedFix) == "" {
		return
	}
	// 43 实弹（flow_map.rs:1520）：OCR 等插件常在 comment 正文里已贴出完整建议代码，
	// 再单独渲染一份 SuggestedFix 会造成 100% 重复刷屏——核心片段已出现则跳过。
	if fixDuplicatedInComment(f.Comment, f.SuggestedFix) {
		return
	}
	n := codeFenceLen(f.SuggestedFix)
	fenceStr := strings.Repeat("`", n)
	lines := strings.Count(strings.TrimRight(f.SuggestedFix, "\n"), "\n") + 1
	if lines > longFixLines {
		fix := strings.ReplaceAll(f.SuggestedFix, "\n", "\n  ")
		fmt.Fprintf(b, "  <details><summary>建议修复（%d 行）</summary>\n\n  %s\n  %s\n  %s\n\n  </details>\n",
			lines, fenceStr, fix, fenceStr)
		return
	}
	fix := strings.ReplaceAll(f.SuggestedFix, "\n", "\n  ")
	fmt.Fprintf(b, "  \n  **建议修复：**\n  %s\n  %s\n  %s\n", fenceStr, fix, fenceStr)
}

// fixDuplicatedInComment 判定 SuggestedFix 是否已在 Comment 正文中实质重复：
// 去所有空白字符后，若长度 >= 24 的核心前缀或全文已包含在 Comment 中则视为重复。
func fixDuplicatedInComment(comment, fix string) bool {
	c := stripSpaces(comment)
	s := stripSpaces(fix)
	if len(s) < 24 || len(c) < len(s)/2 {
		return false
	}
	if strings.Contains(c, s) {
		return true
	}
	// 取前 64 字节（回退到 rune 边界）做前缀命中判定，容忍末尾注释/尾标点细微差异。
	probe := s
	if len(probe) > 64 {
		probe = string([]rune(s)[:min(len([]rune(s)), 40)])
	}
	return len(probe) >= 24 && strings.Contains(c, probe)
}

func stripSpaces(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if !unicode.IsSpace(r) && r != '`' && r != '′' {
			b.WriteRune(r)
		}
	}
	return b.String()
}
