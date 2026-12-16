// report_analyst_ext.go —— 深度报告输出契约扩展（#210/#211/#212）：报告头元
// 信息表、结论阻塞/建议计数、变更总结（按类）、七维影响面、设计风险分级、
// 已核段、位置/问题/改法三列表与结构维度结构化字段。全部 N=0 省略。

package reportview

import (
	"fmt"
	"strings"

	"github.com/oagentkit/guardx/fence"
	"github.com/yi-nology/argus/internal/domain"
	"github.com/yi-nology/argus/internal/plugin"
)

// tableCellMax 三列表「问题/改法」单元格 runes 上限（mr-review 输出纪律 ≤20 字；
// 超长截断留痕，完整内容仍在下方证据链/建议修复块）。
const tableCellMax = 20

var tableCellReplacer = strings.NewReplacer("|", "\\|", "\n", " ", "\r", " ")

// safeTableCell 表格单元格消毒：不可信转义 + 换行/竖线折叠 + runes 截断留痕。
func safeTableCell(s string, maxRunes int) string {
	s = strings.TrimSpace(fence.EscapeUntrusted(s))
	s = tableCellReplacer.Replace(s)
	r := []rune(s)
	if maxRunes > 0 && len(r) > maxRunes {
		return string(r[:maxRunes]) + "…"
	}
	return s
}

// analystCountsSuffix 结论行阻塞/建议计数（#212，规则可复算不交模型）：
// 阻塞 = critical/high，建议 = 其余（medium/low）。零意见也输出（0 阻塞 / 0 建议）。
func analystCountsSuffix(r Report) string {
	var blocking, advice int
	for _, f := range r.Findings {
		switch strings.ToLower(f.Severity) {
		case severityCritical, plugin.SeverityHigh:
			blocking++
		default:
			advice++
		}
	}
	return fmt.Sprintf("（%d 阻塞 / %d 建议）", blocking, advice)
}

// renderAnalystHeaderTable 报告头元信息表（#212）：项目|分支|规模|提交|流水线|
// head。全部字段为空时整表省略；空格用「—」。单元格走 safeTableCell（长值截断）。
func renderAnalystHeaderTable(b *strings.Builder, r Report) {
	if strings.TrimSpace(r.Project) == "" && strings.TrimSpace(r.Branch) == "" &&
		strings.TrimSpace(r.BaseBranch) == "" && r.CommitCount == 0 &&
		strings.TrimSpace(r.CIStatus) == "" && strings.TrimSpace(r.HeadSHA) == "" {
		return
	}
	project := orDash(r.Project)
	branch := "—"
	if r.Branch != "" {
		branch = r.Branch
		if r.BaseBranch != "" {
			branch += " → " + r.BaseBranch
		}
	} else if r.BaseBranch != "" {
		branch = "→ " + r.BaseBranch
	}
	scale := "—"
	if s := analystScaleLine(r); s != "" {
		scale = strings.TrimPrefix(s, "规模：")
	}
	commits := "—"
	if r.CommitCount > 0 {
		commits = fmt.Sprintf("%d", r.CommitCount)
	}
	pipeline := "—"
	if ci := ciStatusLabel(r.CIStatus); ci != "" {
		pipeline = ci
	}
	head := "—"
	if h := strings.TrimSpace(r.HeadSHA); h != "" {
		head = h
		if len(head) > 12 {
			head = head[:12]
		}
	}
	b.WriteString("\n\n| 项目 | 分支 | 规模 | 提交 | 流水线 | head |\n|---|---|---|---|---|---|\n")
	fmt.Fprintf(b, "| %s | %s | %s | %s | %s | %s |\n",
		safeTableCell(project, 60), safeTableCell(branch, 60), safeTableCell(scale, 60),
		commits, safeTableCell(pipeline, 24), safeTableCell(head, 24))
}

func orDash(s string) string {
	if strings.TrimSpace(s) == "" {
		return "—"
	}
	return s
}

// renderChangeSummary 变更总结段（#210）：R2 摘要原文 + analyst 按类归纳
// （功能/缺陷修复/重构/配置与 CI/依赖/数据与协议/测试），均空则整段省略。
func renderChangeSummary(b *strings.Builder, r Report) {
	summary := strings.TrimSpace(r.Summary)
	var cs *plugin.ChangeSummary
	if r.Analyst != nil {
		cs = r.Analyst.Summary
	}
	hasCats := cs != nil && !cs.Empty()
	if summary == "" && !hasCats {
		return
	}
	b.WriteString("\n### 变更总结\n\n")
	if summary != "" {
		b.WriteString(fence.EscapeUntrusted(summary))
		b.WriteString("\n")
	}
	if hasCats {
		cats := []struct {
			label string
			items []string
		}{
			{"功能", cs.Features}, {"缺陷修复", cs.Fixes}, {"重构", cs.Refactors},
			{"配置与 CI", cs.ConfigCI}, {"依赖", cs.Dependencies},
			{"数据与协议", cs.DataProtocol}, {"测试", cs.Tests},
		}
		for _, c := range cats {
			if len(c.items) == 0 {
				continue
			}
			fmt.Fprintf(b, "\n**%s**\n", c.label)
			for _, it := range c.items {
				fmt.Fprintf(b, "- %s\n", fence.EscapeUntrusted(it))
			}
		}
	}
}

// renderImpactMatrix 影响面语义七维矩阵（#210）：有内容才渲染，空维省略。
func renderImpactMatrix(b *strings.Builder, m *plugin.ImpactMatrix) {
	if m == nil || m.Empty() {
		return
	}
	b.WriteString("\n### 影响面（语义七维）\n")
	dims := []struct{ label, val string }{
		{"调用方", m.Callers}, {"对外契约", m.Contract}, {"数据", m.Data},
		{"运行时", m.Runtime}, {"部署", m.Deploy}, {"可观测性", m.Observability},
		{"测试兜底", m.Tests},
	}
	for _, d := range dims {
		if s := strings.TrimSpace(d.val); s != "" {
			fmt.Fprintf(b, "\n- **%s**：%s", d.label, fence.EscapeUntrusted(s))
		}
	}
	b.WriteString("\n")
}

// renderRiskGrades 设计风险分级（#210）：高/中/低 + 证据说明；空省略。
func renderRiskGrades(b *strings.Builder, grades []plugin.RiskGrade) {
	if len(grades) == 0 {
		return
	}
	b.WriteString("\n### 设计风险分级\n\n| 级别 | 说明 |\n|---|---|\n")
	for _, g := range grades {
		fmt.Fprintf(b, "| %s | %s |\n", safeTableCell(g.Level, 12), safeTableCell(g.Note, 120))
	}
}

// renderCheckedSection 「已核」段（#212）：调用方/边界值/兼容性/测试覆盖/已有
// 讨论处置；五格全空整段省略。
func renderCheckedSection(b *strings.Builder, c *plugin.CheckedSection) {
	if c == nil || c.Empty() {
		return
	}
	b.WriteString("\n### 已核\n")
	items := []struct{ label, val string }{
		{"调用方", c.Callers}, {"边界值", c.Boundary}, {"兼容性", c.Compat},
		{"测试覆盖", c.Tests}, {"已有讨论", c.Discussions},
	}
	for _, it := range items {
		if s := strings.TrimSpace(it.val); s != "" {
			fmt.Fprintf(b, "\n- **%s**：%s", it.label, fence.EscapeUntrusted(s))
		}
	}
	b.WriteString("\n")
}

// renderProblemTable 位置|问题|改法 三列表（#212）：单元格超长截断留痕；
// 下方明细块保留完整评语/证据链/建议修复。
func renderProblemTable(b *strings.Builder, items []domain.Finding) {
	if len(items) == 0 {
		return
	}
	b.WriteString("\n| 位置 | 问题 | 改法 |\n|---|---|---|\n")
	for _, f := range items {
		loc := fmt.Sprintf("%s:%d", f.File, f.Line)
		fix := strings.TrimSpace(f.SuggestedFix)
		if fix == "" {
			fix = "—"
		}
		fmt.Fprintf(b, "| %s | %s | %s |\n",
			safeTableCell(loc, 40), safeTableCell(f.Comment, tableCellMax), safeTableCell(fix, tableCellMax))
	}
}

// renderDesignDecision 结构维度结构化裁决（#211）：阻塞/只做一件事/保留现状。
func renderDesignDecision(b *strings.Builder, d *plugin.Design) {
	blocking := "否"
	if d.Blocking {
		blocking = "是"
	}
	fmt.Fprintf(b, "\n**阻塞合入**：%s\n", blocking)
	if fm := strings.TrimSpace(d.FirstMove); fm != "" {
		fmt.Fprintf(b, "\n**如果只做一件事**：%s\n", fence.EscapeUntrusted(fm))
	}
	if d.KeepAsIs {
		b.WriteString("\n**保留现状**：是（不拆分，避免下轮重复提出）\n")
	}
}
