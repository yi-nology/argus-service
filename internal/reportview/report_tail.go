// report_tail.go —— 标准/最小模板尾部注记：结论概览/运行注记/元信息/A-B 对比/
// 静默计数（自 report.go 拆出，守 400 行结构阈值）。

package reportview

import (
	"fmt"
	"strings"

	"github.com/oagentkit/guardx/fence"
	"github.com/yi-nology/argus/internal/plugin"
)

// summaryFoldSection 变更总结折叠段（#210）：仅 R2 摘要存在时渲染，空串零漂移。
func summaryFoldSection(r Report) string {
	s := strings.TrimSpace(r.Summary)
	if s == "" {
		return ""
	}
	return "\n<details><summary>变更总结（R2）</summary>\n\n" +
		fence.EscapeUntrusted(s) + "\n\n</details>\n"
}

// summaryOverviewLine 结论正下方一行紧凑统计（验收进度 + 按严重度计数），全零返回空串。
func summaryOverviewLine(r Report) string {
	var parts []string
	if r.ShowCompliance && len(r.ACs) > 0 {
		done, total := complianceProgress(r.ACs)
		parts = append(parts, fmt.Sprintf("验收 %d/%d", done, total))
	}
	if len(r.Findings) > 0 {
		var crit, high, med, low int
		for _, f := range r.Findings {
			switch strings.ToLower(f.Severity) {
			case severityCritical:
				crit++
			case plugin.SeverityHigh:
				high++
			case plugin.SeverityMedium:
				med++
			default:
				low++
			}
		}
		var sevParts []string
		if crit > 0 {
			sevParts = append(sevParts, fmt.Sprintf("🔴 %d 严重", crit))
		}
		if high > 0 {
			sevParts = append(sevParts, fmt.Sprintf("🔴 %d 高危", high))
		}
		if med > 0 {
			sevParts = append(sevParts, fmt.Sprintf("🟡 %d 中危", med))
		}
		if low > 0 {
			sevParts = append(sevParts, fmt.Sprintf("⚪ %d 低危", low))
		}
		parts = append(parts, "意见 "+strings.Join(sevParts, " · "))
	}
	return strings.Join(parts, " ｜ ")
}

// renderOpsNotes 降级说明与完备性检查合一折叠（报告瘦身 2.0）：避免「插件降级说明」
// 与「完备性检查」把同一个失败插件连续说两遍。技能互斥注记（MutexNotes）同折叠
// ——互斥让位是刻意收口，与降级并列展示但不进完备性失败。
func renderOpsNotes(b *strings.Builder, r Report) {
	if len(r.Degraded) == 0 && len(r.Completeness) == 0 && len(r.MutexNotes) == 0 && len(r.Coverage) == 0 && len(r.UnreviewedFiles) == 0 {
		return
	}
	var notes []string
	for _, d := range r.Degraded {
		notes = append(notes, fence.EscapeUntrusted(d))
	}
	for _, c := range r.Completeness {
		// 若 Degraded 已记录插件失败原因，完备性里重复出现的「以下插件未实际产出：…」去重跳过。
		if len(r.Degraded) > 0 && strings.Contains(c, "以下插件未实际产出") {
			continue
		}
		notes = append(notes, "覆盖不完整："+fence.EscapeUntrusted(c))
	}
	for _, c := range r.Coverage {
		notes = append(notes, "覆盖范围："+fence.EscapeUntrusted(c))
	}
	if line := unreviewedLine(r.UnreviewedFiles); line != "" {
		notes = append(notes, line)
	}
	for _, m := range r.MutexNotes {
		notes = append(notes, fence.EscapeUntrusted(m))
	}
	if len(notes) == 0 {
		return
	}
	title := fmt.Sprintf("插件降级说明（%d 项）", len(notes))
	if len(r.Completeness) > 0 {
		title = fmt.Sprintf("⚠️ 完备性检查与运行注记（%d 项）", len(notes))
	} else if len(r.Coverage) > 0 {
		title = fmt.Sprintf("覆盖范围与运行注记（%d 项）", len(notes))
	}
	fmt.Fprintf(b, "\n<details><summary>%s</summary>\n\n", title)
	for _, n := range notes {
		fmt.Fprintf(b, "- %s\n", n)
	}
	b.WriteString("\n</details>\n")
}

// renderMeta 元信息尾注节（耗时/成本/交叉审查/抑制计数/CI 状态）。
func renderMeta(b *strings.Builder, r Report) {
	meta := fmt.Sprintf("task `%s` · 插件: %s · 耗时 %ds · tokens %d",
		r.TaskID, strings.Join(r.Plugins, ","), int(r.Elapsed.Seconds()), r.Tokens)
	if r.CostUSD > 0 {
		meta += fmt.Sprintf(" · 成本 ≈ $%.4f", r.CostUSD)
	}
	if ci := ciStatusLabel(r.CIStatus); ci != "" {
		meta += " · " + ci
	}
	fmt.Fprintf(b, "\n> %s\n", meta)
	if r.CrossReview != "" {
		fmt.Fprintf(b, "> 🤝 交叉审查：%s\n", fence.EscapeUntrusted(r.CrossReview))
	}
}

// abCompareLine A/B 对比单行（mutexMode=ab）：组内各专家独有/共识计数直接
// 可见（选型结论一眼扫到，不折叠进注记）。无对比/无计数返回 ""。
func abCompareLine(ab *plugin.ABCompareReport) string {
	if ab == nil || len(ab.Groups) == 0 {
		return ""
	}
	var parts []string
	for _, g := range ab.Groups {
		segs := make([]string, 0, len(g.Members)+1)
		for _, m := range g.Members {
			segs = append(segs, fmt.Sprintf("%s 独有 %d", m, g.Exclusive[m]))
		}
		segs = append(segs, fmt.Sprintf("共识 %d", g.Shared))
		parts = append(parts, fmt.Sprintf("⚖️ A/B 对比（%s）：%s", g.Group, strings.Join(segs, " · ")))
	}
	return strings.Join(parts, " ｜ ")
}

// silencedLine 仓级回复控制静默计数行（v8.4.1）：三模板共用，保证「级别地板
// 以下 / 超出条数上限」被静默的条数在回复里可见。零静默返回 ""。
func silencedLine(r Report) string {
	if r.SilencedFloor == 0 && r.SilencedCap == 0 {
		return ""
	}
	reasons := make([]string, 0, 2)
	if r.SilencedFloor > 0 {
		floor := r.SilenceFloor
		if floor == "" {
			floor = "设置"
		}
		reasons = append(reasons, fmt.Sprintf("%d 条低于 %s 级别", r.SilencedFloor, floor))
	}
	if r.SilencedCap > 0 {
		reasons = append(reasons, fmt.Sprintf("%d 条超出条数上限", r.SilencedCap))
	}
	return fmt.Sprintf("> 🔇 按仓库设置静默 %d 条（%s）；完整审查结果保留在任务记录。\n",
		r.SilencedFloor+r.SilencedCap, strings.Join(reasons, "，"))
}
