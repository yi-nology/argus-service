// Package reportview 回帖报告模板渲染（design §11 实现契约）。
// 独立成包以便单测覆盖渲染；纯函数、无 IO。
package reportview

import (
	"fmt"
	"strings"
	"time"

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
	Note   string // 判定/降级原因（Detail；非 implemented 且有独立说明时随证据展示）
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

	// UnreviewedFiles 因 diff 长度预算未纳入审查的文件路径（#221；空 = 无截断）。
	UnreviewedFiles []string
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
	// BotSummary 本次审查使用的 Bot 摘要（V12-b）；空 = 未绑定 Bot。
	BotSummary string
	// Workflow 工作流执行摘要（V13-a）；nil = 非工作流任务。
	Workflow *plugin.WorkflowRunSummary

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
	// PRState/MergeStatus/PRDraft PR 状态元数据（#217）：opened/空且无草稿/冲突时
	// 不渲染任何注记（零漂移）；仅非普通态加标注，纯提示不改变裁决。
	PRState     string
	MergeStatus string
	PRDraft     bool
	// Summary R2 变更摘要原文（#210）：analyst 渲染「变更总结」段、standard 可
	// 折叠展示；空 = 无摘要（N=0 省略，零行为漂移）。
	Summary string
	// Project/Branch/BaseBranch/CommitCount 报告头元信息（#212：项目|分支|规模|
	// 提交|流水线|head 表；由 runner 从 PRContext 装配）。空/0 = 该格省略「—」。
	Project     string
	Branch      string
	BaseBranch  string
	CommitCount int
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
	// #217 PR 状态注记：opened/空且无草稿/冲突零漂移。
	if note := PRStatusNote(r.PRState, r.MergeStatus, r.PRDraft); note != "" {
		fmt.Fprintf(&b, "\n> ⚠️ %s\n", note)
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
	// #210 变更总结（standard 折叠展示；无摘要不渲染，既有输出零漂移）。
	b.WriteString(summaryFoldSection(r))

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
