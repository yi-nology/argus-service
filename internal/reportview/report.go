// Package reportview 回帖报告模板渲染（design §11 实现契约）。
// 独立成包以便单测覆盖渲染；纯函数、无 IO。
package reportview

import (
	"fmt"
	"strings"
	"time"

	"github.com/oagentkit/guardx/fence"
	"github.com/yi-nology/argus/internal/domain"
	"github.com/yi-nology/argus/internal/plugin"
	"github.com/yi-nology/argus/internal/reporttmpl"
)

// severityCritical 严重度四档扩展词（与 report_analyst.go 同口径）。
const severityCritical = "critical"

// ReportHeaderPrefix 报告评论 HTML 注释头前缀（人不可见，机器定位用：§10.1 审计可追溯 +
// review_targets 记录损坏时的扫描兜底）。
const ReportHeaderPrefix = "<!-- argus:report "

// ReportHeaderHTML 生成某任务的报告头（前缀单一出处，改头格式只动常量）。
func ReportHeaderHTML(taskID, headSHA, version string) string {
	return ReportHeaderPrefix + fmt.Sprintf("task_id=%s head=%s ver=%s -->", taskID, headSHA, version)
}

// ACCheckView 单条验收清单渲染条目。
type ACCheckView struct {
	ID     string
	Text   string
	Status string // implemented|partial|missing|unverifiable
	Evid   string // 证据 file:line 或差距说明
}

// Icon 状态图标。
func (v ACCheckView) Icon() string {
	switch v.Status {
	case plugin.ACImplemented:
		return "✅"
	case plugin.ACPartial:
		return "⚠️"
	case plugin.ACMissing:
		return "❌"
	default:
		return "❓" // unverifiable：需人工确认
	}
}

// ScopeView 需求外改动条目。
type ScopeView struct {
	File string
	Note string
}

// Report 报告输入（由 workflow/poster 组装，渲染函数不做业务判断）。
type Report struct {
	TaskID  string
	HeadSHA string
	Version string
	// Kind 任务 kind（domain.TaskKind* 词表）——报告标题按 kind 取（此前写死
	// 「需求复核报告」，code_review/visual_check/写作面全被套需求壳）。空 =
	// 回退需求复核标题（装配失误不炸报告面）。
	Kind      string
	ReqSource string // "issue #12" | "PR 描述" | ""（空渲染"未关联需求"）
	// Template 报告契约模板键（v6.10.0：standard|analyst|minimal，词单源
	// reporttmpl——runner 经 reporttmpl.Resolve 裁决后写入）。空/未知值回退
	// standard 渲染（防组装失误炸报告面）。
	Template string

	// 需求复核段：ACs 为空且 ShowCompliance=true 时渲染"无验收清单"分支（§11 N=0 分支）；
	// false = code_review-only 任务，整段省略。
	ShowCompliance bool
	ACs            []ACCheckView
	ScopeCreep     []ScopeView

	Findings []domain.Finding

	// ImpactSection 影响面段（v3.183.0）：runner 从影响面快照预渲染
	//（impactview.RenderReportSection——details 折叠 + mermaid/列表），空 = 整段
	// 省略。预渲染字符串而非结构体，reportview 保持纯模板零新依赖。
	ImpactSection string

	// Decision 合入决策简报（#137 report_mode=simple/both；runner 规则结论+
	// LLM 三段预渲染）。空 = detailed 模式不产出。Render 不消费——简报由
	// poster 独立成第二条评论（决策者看简报、作者看深度报告，高低搭配）。
	Decision string
	// ReportMode 生效的报告模式（reportmode.Simple|Detailed|Both；空默认 detailed，
	// 但 Decision 非空且 ReportMode 为空时 poster 兼容按 both 处理）。
	ReportMode string

	// TraceSection 需求追溯链段（批 F）：runner 从 Artifacts 预渲染
	//（issue→AC→代码→测试四环+断链摘要），空 = 整段省略。零裁决影响。
	TraceSection string

	// Completeness 完备性失败项（G4 v3.11.0；nil = 全部通过或未启用）。
	// 独立段而非 Degraded：完备性是覆盖事实（审得全不全），与插件降级说明分开展示。
	Completeness []string
	// Coverage 覆盖范围注记（V11 B1）：插件自报 coverage 时逐条渲染
	//「覆盖 X/Y 文件（跳过 N）」；nil = 无插件自报覆盖。
	Coverage []string
	// ExecutionMode / Harness 执行模式标签（V11 B3）：delegated 时渲染
	//「执行引擎：name（delegated）」；空 = native 不渲染。
	ExecutionMode string
	Harness       string

	// MutexNotes 技能互斥注记（#OCR 适配）：exclusive 让位/ab 成团——与运行
	// 注记同折叠展示（刻意收口不是覆盖缺口，不进完备性失败）。
	MutexNotes []string
	// ABCompare A/B 对比（mutexMode=ab）：单行摘要直接可见（选型结论一眼扫到）。
	ABCompare *plugin.ABCompareReport

	// 结论段
	VerdictText string // 已映射好图标与文案（⛔/⚠️/💬/✅ …），渲染层不再判断
	Rule        string // 命中的 R5 规则（R5.1..R5.5，可空）

	// 元信息行（ARGUS_REPORT_META 控制，默认开）
	Meta        bool
	Plugins     []string
	Elapsed     time.Duration
	Tokens      int
	CostUSD     float64  // 任务级估算成本（ARGUS_LLM_COST_* 配置费率；0 = 不渲染）
	CrossReview string   // 交叉审查编队注记（空 = 无编队参与）
	Degraded    []string // 降级注明（插件未参与原因）
	Suppressed  int      // 被误报抑制的 finding 数（脚注）
	// 上次审查后增量段（G1 finding 跨推送生命周期）：历史意见处置归因计数，
	// 由 runner 从 Store.PrintResolutionCounts 填充；全零时整段不渲染。
	PriorAddressed int // 上轮意见已按 diff 归因为已修复
	PriorIgnored   int // 上轮意见被人工忽略
	PriorPending   int // 上轮意见所在代码已变动但尚未确认修复（仍需关注）
	// SilencedFloor/SilencedCap 仓级回复控制静默计数（v8.4.1）：floor 低于
	// 级别地板 / cap 超出数量上限被从回复面移除的条数。非零时报告尾注必须
	// 如实展示——「静默」不等于「没审」，用户需要知道过滤发生了多少。
	SilencedFloor int
	SilencedCap   int
	SilenceFloor  string // 生效的级别地板词（critical|high|medium|low；空=未设）
	// MaxInlineComments 行内评论上限（v3.15.0 .reviewagents.yaml review.max_comments；
	// 0 = 不限）。钳制发生在 poster，超限注明进 Degraded。
	MaxInlineComments int
	// FixHint 在 finding 行附「@argus fix fp:」修复入口提示（v3.85.0；服务级
	// ARGUS_FIX_AGENT 启用时由 runner 置 true）。
	FixHint bool

	// Analyst 分析师综合段产物（v6.10.0；仅 Template=analyst 时由 runner 从
	// out.Analyst 注入）。各段 nil/空 = 渲染省略（N=0 分支纪律）——综合段失败
	// 降级时 Analyst 为 nil，退化为 standard 骨架。
	Analyst *plugin.AnalystSections

	// ScaleFiles/ScaleAdditions/ScaleDeletions 变更规模统计（v6.11.0；runner
	// 从 DiffContext 汇总，analyst 报告头「N 文件 +A/−B」形态）。ScaleFiles=0
	// 时规模行整行省略（无 diff 的写作/问答任务不渲染空统计）。
	ScaleFiles     int
	ScaleAdditions int
	ScaleDeletions int
	// CIStatus head SHA 合并 CI 状态（v6.11.0；统一词表 pending|running|success|
	// failure|error|canceled，空 = 未取到——meta 行省略该段，不显式报"无"）。
	CIStatus string
}

// Render 渲染整份 markdown 报告（含 HTML 注释头）。按 Template 分发：
// standard = 现状清单式报告（缺省，零漂移）；analyst = 分析师深度报告（例文
// 骨架：声明对照表→风险链→坏味→结构维度→测试缺口/待确认）；minimal = 结论+
// 高危极简。未知/空模板回退 standard（组装失误不炸报告面）。
func Render(r Report) string {
	switch r.Template {
	case reporttmpl.Analyst:
		return renderAnalyst(r)
	case reporttmpl.Minimal:
		return renderMinimal(r)
	default:
		return renderStandard(r)
	}
}

// reportTitle 报告标题按任务 kind 取（domain.TaskKind* 词表单源；未识别/空
// 回退需求复核——装配失误不炸报告面）。compliance 段的「需求源」后缀由
// renderCompliance 续写（标题行不带尾换行的相邻写契约保持不变）。
func reportTitle(kind string) string {
	switch kind {
	case "code_review":
		return "## 📋 Argus 代码审查报告"
	case "visual_check":
		return "## 📋 Argus 视觉检查报告"
	case "ci_analysis":
		return "## 📋 Argus CI 失败归因报告"
	case "describe", "changelog", "diff_preview":
		return "## ✍️ Argus 写作产物"
	default: // requirement_compliance / 空 / 未知
		return "## 📋 Argus 需求复核报告"
	}
}

// renderStandard 标准模板（报告瘦身 2.0：结论先行 + 一行计数摘要 → 问题 AC /
// 已实现折叠 → 高中危意见 / 低危与长修复折叠 → 影响面/追溯链 → 降级与完备性合一折叠）。
func renderStandard(r Report) string {
	var b strings.Builder
	b.WriteString(ReportHeaderHTML(r.TaskID, r.HeadSHA, r.Version))
	b.WriteString("\n" + reportTitle(r.Kind))
	if line := executionModeLine(r); line != "" {
		b.WriteString("\n" + line + "\n")
	}

	if r.ShowCompliance {
		renderComplianceSource(&b, r)
	} else {
		b.WriteString("\n")
	}

	// 结论先行：打开 MR 第一屏即见裁决与问题分布，不再滑到最底部找结论。
	b.WriteString("\n### 结论: ")
	b.WriteString(r.VerdictText)
	if r.Rule != "" {
		fmt.Fprintf(&b, "（%s）", r.Rule)
	}
	b.WriteString("\n")
	if sum := summaryOverviewLine(r); sum != "" {
		fmt.Fprintf(&b, "> %s\n", sum)
	}

	if r.ShowCompliance {
		renderCompliance(&b, r)
	}

	if len(r.Findings) > 0 {
		renderFindings(&b, r)
	}

	if r.ImpactSection != "" {
		b.WriteString(r.ImpactSection)
	}
	if r.TraceSection != "" {
		b.WriteString(r.TraceSection)
	}

	renderOpsNotes(&b, r)
	if line := abCompareLine(r.ABCompare); line != "" {
		b.WriteString("\n" + line)
	}

	if r.Meta {
		renderMeta(&b, r)
	}
	// 静默计数与历史意见处置交代不受 ARGUS_REPORT_META 开关影响：过滤掉的
	// 意见需要可见交代，否则用户看到的是「漏报」而不是「按设置静默」。
	renderFindingAccounting(&b, r)
	b.WriteString(silencedLine(r))
	return b.String()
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

// executionModeLine delegated 模式的执行引擎标签（V11 B3）；native 返回空。
func executionModeLine(r Report) string {
	if r.ExecutionMode != "delegated" {
		return ""
	}
	name := strings.TrimSpace(r.Harness)
	if name == "" {
		name = "unknown"
	}
	return "> 执行引擎：" + fence.EscapeUntrusted(name) + "（delegated）"
}

// renderOpsNotes 降级说明与完备性检查合一折叠（报告瘦身 2.0）：避免「插件降级说明」
// 与「完备性检查」把同一个失败插件连续说两遍。技能互斥注记（MutexNotes）同折叠
// ——互斥让位是刻意收口，与降级并列展示但不进完备性失败。
func renderOpsNotes(b *strings.Builder, r Report) {
	if len(r.Degraded) == 0 && len(r.Completeness) == 0 && len(r.MutexNotes) == 0 && len(r.Coverage) == 0 {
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

// evidenceLine Finding.Evidence 证据行（v6.18.0）：非空返回 indent 前缀的
// 「📎 证据：」续行（⚠️ 校验标注随之透出），空返回 ""——标准意见列表/风险链/
// 坏味组三面共用。转义与 comment 同纪律（敌对输入），换行折叠保列表结构。
// 渲染属性不入指纹，本行只读 Finding.Evidence。
func evidenceLine(f domain.Finding, indent string) string {
	ev := strings.TrimSpace(fence.EscapeUntrusted(f.Evidence))
	if ev == "" {
		return ""
	}
	ev = strings.ReplaceAll(ev, "\n", " ")
	return indent + "📎 证据：" + ev + "\n"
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
