// checksummary.go —— check run 的 summary/title 组装（自 checkposter.go 拆出，
// 守 400 行阈值）。纯函数，无 IO。
package platformcheck

import (
	"fmt"
	"strings"

	"github.com/yi-nology/argus/internal/domain"
)

// 注解文案的平台长度护栏（GitHub message 上限 64KB、title 上限 255），
// 统一收到更小值：超长评语是模型跑偏，截断展示比整单 422 便宜。
const (
	maxAnnotationMessage = 4000
	maxAnnotationTitle   = 200
)

// annotationTitle 注解标题：严重度 + 评语首行（截断）。
func annotationTitle(f domain.Finding) string {
	head := f.Comment
	if i := strings.IndexAny(head, "\r\n"); i >= 0 {
		head = head[:i]
	}
	head = strings.TrimSpace(head)
	if head == "" {
		head = f.Severity
	}
	return clampRunes(fmt.Sprintf("[%s] %s", f.Severity, head), maxAnnotationTitle)
}

// buildSummary check run summary（markdown）：结论 + 分级计数 + 报告链接。
// 意见全文不进 summary（annotations 已钉行内，详报在总结评论/报告里）。
func buildSummary(verdict string, findings []domain.Finding, reportURL string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "**Argus 审查结论**：%s\n\n", verdictText(verdict))
	if len(findings) == 0 {
		b.WriteString("本轮无审查意见。\n")
	} else {
		fmt.Fprintf(&b, "共 %d 条意见", len(findings))
		if by := severityCounts(findings); by != "" {
			fmt.Fprintf(&b, "（%s）", by)
		}
		n := 0
		for _, f := range findings {
			if f.File != "" && f.Line > 0 {
				n++
			}
		}
		if n < len(findings) {
			fmt.Fprintf(&b, "，其中 %d 条已钉到文件行（其余见报告）", n)
		}
		b.WriteString("。\n")
	}
	if reportURL != "" {
		fmt.Fprintf(&b, "\n完整报告：[任务详情](%s)\n", reportURL)
	}
	return b.String()
}

// severityCounts 分级计数的人读串（high×2, medium×1…，严重度降序；空=无可统计）。
func severityCounts(findings []domain.Finding) string {
	counts := map[string]int{}
	for _, f := range findings {
		counts[f.Severity]++
	}
	var parts []string
	for _, sev := range []string{domain.SeverityCritical, domain.SeverityHigh, domain.SeverityMedium, domain.SeverityLow} {
		if n := counts[sev]; n > 0 {
			parts = append(parts, fmt.Sprintf("%s×%d", sev, n))
			delete(counts, sev)
		}
	}
	// 词表外严重度（理论上 NormalizeSeverity 已拦）如实尾附，不静默丢计数。
	for sev, n := range counts {
		parts = append(parts, fmt.Sprintf("%s×%d", sev, n))
	}
	return strings.Join(parts, ", ")
}

// clampRunes 按 rune 截断（避免切碎多字节字符），超限以省略号收尾。
func clampRunes(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max-1]) + "…"
}
