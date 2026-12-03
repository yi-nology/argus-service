// Package reportview 回帖报告模板渲染（design §11 实现契约）。
// 独立成包以便单测覆盖渲染；纯函数、无 IO。
package reportview

import (
	"fmt"
	"strings"
	"time"

	"github.com/oagentkit/guardx/fence"
	"github.com/yi-nology/argus/internal/dispatch"
	"github.com/yi-nology/argus/internal/domain"
	"github.com/yi-nology/argus/internal/plugin"
	"github.com/yi-nology/argus/internal/reporttmpl"
)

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

// renderStandard 标准模板（v6.10.0 前唯一形态，行为逐字节保留）。
func renderStandard(r Report) string {
	var b strings.Builder
	b.WriteString(ReportHeaderHTML(r.TaskID, r.HeadSHA, r.Version))
	b.WriteString("\n" + reportTitle(r.Kind))

	if r.ShowCompliance {
		renderCompliance(&b, r) // 续写「（需求源: …）」并收行
	} else {
		b.WriteString("\n")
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

	if len(r.Degraded) > 0 {
		b.WriteString("\n<details><summary>插件降级说明</summary>\n\n")
		for _, d := range r.Degraded {
			fmt.Fprintf(&b, "- %s\n", fence.EscapeUntrusted(d))
		}
		b.WriteString("\n</details>\n")
	}

	if len(r.Completeness) > 0 {
		b.WriteString("\n### ⚠️ 完备性检查（覆盖可能不完整）\n")
		for _, c := range r.Completeness {
			fmt.Fprintf(&b, "- %s\n", fence.EscapeUntrusted(c))
		}
	}

	b.WriteString("\n### 结论: ")
	b.WriteString(r.VerdictText)
	if r.Rule != "" {
		fmt.Fprintf(&b, "（%s）", r.Rule)
	}
	b.WriteString("\n")

	if r.Meta {
		renderMeta(&b, r)
	}
	// 静默计数不受 ARGUS_REPORT_META 开关影响：过滤掉的意见需要可见交代，
	// 否则用户看到的是「漏报」而不是「按设置静默」。
	b.WriteString(silencedLine(r))
	return b.String()
}

// renderCompliance 验收清单完成度节（含 scope creep）。
func renderCompliance(b *strings.Builder, r Report) {
	src := r.ReqSource
	if src == "" {
		src = "未关联"
	}
	fmt.Fprintf(b, "（需求源: %s）\n", fence.EscapeUntrusted(src))

	done, total := complianceProgress(r.ACs)
	switch {
	case total == 0:
		b.WriteString("\n\n### 验收清单完成度\n\n**无验收清单（需求模糊或未关联，需人工确认）**\n")
	default:
		icon := "✅"
		if done < total {
			icon = "⚠️"
			for _, ac := range r.ACs {
				if ac.Status == plugin.ACMissing || ac.Status == plugin.ACPartial {
					icon = "⛔"
					break
				}
			}
		}
		fmt.Fprintf(b, "\n\n### 验收清单完成度: %d/%d %s\n", done, total, icon)
		// v5.7.1 运行中断 banner：全灭/大面积中断时收敛为顶部一段说明，
		// AC 行只留短后缀（jianmu MR47 实弹：24-30 行同款长文案刷屏）。
		rtFail := 0
		for _, ac := range r.ACs {
			if plugin.IsRuntimeFailDetail(ac.Evid) {
				rtFail++
			}
		}
		if rtFail > 0 {
			fmt.Fprintf(b, "\n> ⚠️ **本轮 %d/%d 条判定被运行中断**（限流/超时类瞬时故障）：判定作废、非需求不可验证；下方逐条仅留短注，建议错峰重跑任务。\n",
				rtFail, total)
		}
		if done == total {
			// 报告瘦身（2026-12-03）：全部实现时逐条清单与结论行重复占屏，
			// 折叠进 details；未全过保持逐条展开——问题行需要醒目。
			fmt.Fprintf(b, "\n<details>\n<summary>验收清单 %d 条全部实现（点击展开）</summary>\n\n", total)
			for _, ac := range r.ACs {
				detail := ac.Evid
				if detail == "" {
					detail = "—"
				}
				fmt.Fprintf(b, "- %s **%s** %s — %s（%s）\n", ac.Icon(), ac.ID,
					fence.EscapeUntrusted(ac.Text), ac.Status, fence.EscapeUntrusted(detail))
			}
			b.WriteString("\n</details>\n")
		} else {
			for _, ac := range r.ACs {
				detail := ac.Evid
				if detail == "" {
					detail = "—"
				}
				fmt.Fprintf(b, "- %s **%s** %s — %s（%s）\n", ac.Icon(), ac.ID,
					fence.EscapeUntrusted(ac.Text), ac.Status, fence.EscapeUntrusted(detail))
			}
		}
	}

	if len(r.ScopeCreep) > 0 {
		b.WriteString("\n### ⚠️ 需求外改动（scope creep）\n")
		for _, sc := range r.ScopeCreep {
			fmt.Fprintf(b, "- %s: %s\n", fence.EscapeUntrusted(sc.File), fence.EscapeUntrusted(sc.Note))
		}
	}
}

// renderFindings 代码审查意见节（指纹短码 + 多行 comment 缩进续行 + 建议修复块）。
func renderFindings(b *strings.Builder, r Report) {
	b.WriteString("\n### 🔍 代码审查意见\n")
	for _, f := range r.Findings {
		by := f.By
		if by == "" {
			by = "argus"
		}
		// 指纹短码：/findings/suppress 可按 fp 直达（反馈闭环，§3.3）。
		// 必须用 merger 写定的入库指纹 f.FP（prints 表身份）；终稿文本已被
		// 复现/R3.5 标注改写，重算必漂移——漂移短码让"最需要抑制的条目"
		// 恰好无法抑制（v3.8.0 修复）。零值回退仅兜底未经 merger 的测试桩。
		fp := f.FP
		if fp == "" {
			fp = plugin.Fingerprint(f.File, f.Comment, f.Line)
		}
		fp = fp[:8]
		// 修复入口（v3.85.0）：服务启用 fixer 时每条意见附一键修复命令
		fpnote := fmt.Sprintf("（fp:%s）", fp)
		if r.FixHint {
			fpnote = fmt.Sprintf("（fp:%s，修复：`@argus fix fp:%s`）", fp, fp)
		}
		// 多行 comment 以两空格缩进续行，保持 markdown 列表结构
		comment := strings.ReplaceAll(strings.TrimSpace(fence.EscapeUntrusted(f.Comment)), "\n", "\n  ")
		if ann := dispatch.SamplesAnnotation(f); ann != "" {
			comment += ann // best-of-N 复现计数（结构化字段，指纹不受影响）
		}
		if ann := dispatch.ConfidenceAnnotation(f); ann != "" {
			comment += ann
		}
		if f.Verified {
			comment += "（✅ 沙箱验证通过）"
		}
		fmt.Fprintf(b, "- `%s:%d` **[%s]** %s — by %s%s\n",
			fence.EscapeUntrusted(f.File), f.Line, strings.ToUpper(f.Severity), comment,
			fence.EscapeUntrusted(by), fpnote)
		b.WriteString(evidenceLine(f, "  "))
		if f.SuggestedFix != "" {
			// v3.91.2 围栏安全渲染：裸内容 + 按内容中最长反引号串动态加长围栏。
			// 此前经 EscapeUntrusted 再进围栏——零宽实体（&#8203;）在围栏内
			// 原样可见、反引号被 ′ 替换污染复制内容；围栏内本无 markdown 语义，
			// 正文流转义在这里帮倒忙（与 poster 行内 suggestion 的裸内容纪律对齐）。
			n := codeFenceLen(f.SuggestedFix)
			fenceStr := strings.Repeat("`", n)
			fix := strings.ReplaceAll(f.SuggestedFix, "\n", "\n  ")
			fmt.Fprintf(b, "  \n  **建议修复：**\n  %s\n  %s\n  %s\n", fenceStr, fix, fenceStr)
		}
	}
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
	if r.Suppressed > 0 {
		fmt.Fprintf(b, "> 另有 %d 条历史意见已被标记为误报，本轮自动抑制。\n", r.Suppressed)
	}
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

// complianceProgress 统计达成数（implemented 计为达成；partial/missing/unverifiable 不计）。
func complianceProgress(acs []ACCheckView) (done, total int) {
	total = len(acs)
	for _, ac := range acs {
		if ac.Status == plugin.ACImplemented {
			done++
		}
	}
	return done, total
}
