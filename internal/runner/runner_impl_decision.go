// runner_impl_decision.go —— 合入决策简报（#137 report_mode=simple/both）。
//
// 分流与降级：
//   - mode ∈ {simple, both} 才生成；detailed 返回空（零行为漂移）。
//   - 结论段由规则拼装（verdict+severity 统计 → Go/有条件 Go/No-Go 词表），
//     不信任生成模型自由发挥；LLM 只产「对照/风险摘要/必做清单」三段。
//   - LLM 失败降级为规则版简报（结论 + findings 统计，无声称对照段）——简报
//     是增强面，任何失败不阻断审查主链路（与 CIStatus best-effort 同纪律）。
package runner

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/yi-nology/argus/internal/domain"
	"github.com/yi-nology/argus/internal/plugin"
	"github.com/yi-nology/argus/internal/reportmode"
	"github.com/yi-nology/argus/internal/reportview"
	"github.com/yi-nology/argus/internal/reviewflow"
	"github.com/yi-nology/argus/internal/storage"
	"github.com/yi-nology/argus/internal/writing"
)

// 结论词表（决策简报专用，规则可复算）。
const (
	DecisionGo         = "Go"
	DecisionCondGo     = "有条件 Go"
	DecisionNoGo       = "No-Go"
	decisionNoFindings = "（无未解决意见）"
)

// decisionConclusion 规则结论：verdict 主判 + critical/high 阻断级联动（#202）。
//   - request_changes 或存在任意 critical 意见 → No-Go（禁止合入）
//   - 存在 high 意见（非 request_changes）→ 有条件 Go（须完成必做清单）
//   - approve / comment 且无 critical/high → Go：必做清单只收阻断级
//     （critical/high），medium/low 仅建议归风险摘要，不得把 0 高危 MR 读成阻断
//     （MR!283 复盘：comment+6 medium 被列 7 项必做清单、读成阻断）
//   - 未知/空裁决 → 保守 有条件 Go
//
// advisory（ReviewPolicy 绑定层 #16 后半批次 4）：true=整任务降级 advisory，
// findings 只作参考不阻断裁决——跳过 No-Go 分支；仅 critical/high 存在时
// 有条件 Go（清单仍列阻断级），否则 Go。
func decisionConclusion(verdict string, critical, high, total int, advisory bool) string {
	if advisory {
		if critical > 0 || high > 0 {
			return DecisionCondGo
		}
		return DecisionGo
	}
	switch {
	case verdict == "request_changes" || critical > 0:
		return DecisionNoGo
	case high > 0:
		return DecisionCondGo
	case verdict == "approve" || verdict == "comment":
		return DecisionGo
	default:
		return DecisionCondGo
	}
}

// decisionHeadline 简报头部硬口径行（规则可复算）：阻断/非阻断二值化，
// 避免读者从「有条件 Go」与多行清单里自行揣测是否阻断。
func decisionHeadline(verdict string, critical, high, medium, low int, advisory bool) string {
	if advisory {
		return "> 合入判定：**非阻断（advisory）**｜意见仅作参考，不阻断合入\n\n"
	}
	if critical > 0 || high > 0 {
		return fmt.Sprintf("> 合入判定：**阻断**（须完成下方必做清单）｜critical %d · high %d\n\n",
			critical, high)
	}
	if verdict == "request_changes" {
		// 裁决要求修改但无 critical/high（如需求复核 R5.1 未达标）：不指向必做清单
		// （清单只收阻断级），避免「阻断 +（无阻断项）」自相矛盾（MR#876 实弹）。
		return "> 合入判定：**阻断**（裁决要求修改）｜无 critical/high 级意见\n\n"
	}
	return fmt.Sprintf("> 合入判定：**非阻断**（0 高危）｜建议 %d 条（medium %d · low %d），不阻断合入\n\n",
		medium+low, medium, low)
}

// riskBelowFloor 任务影响风险低于策略下限（#16 后半批次 4 minImpactRisk
// 消费）：floor 空=不限；任务风险未知（""）不触发——避免静默漏审，与
// workflow when 未知风险 fail-open 防漏审同口径。
func riskBelowFloor(taskRisk, floor string) bool {
	if floor == "" || taskRisk == "" {
		return false
	}
	rank := map[string]int{reviewflow.RiskLow: 0, reviewflow.RiskMedium: 1, reviewflow.RiskHigh: 2}
	tr, ok1 := rank[taskRisk]
	fr, ok2 := rank[floor]
	if !ok1 || !ok2 {
		return false
	}
	return tr < fr
}

// severityCounts 四档计数（critical/high/medium/low；词表外 severity 归 low 统计）。
func severityCounts(fs []domain.Finding) (critical, high, medium, low int) {
	for _, f := range fs {
		switch strings.ToLower(strings.TrimSpace(f.Severity)) {
		case "critical":
			critical++
		case "high":
			high++
		case "medium":
			medium++
		default:
			low++
		}
	}
	return critical, high, medium, low
}

// buildDecisionReport 决策简报全文（含结论段）；mode 不需要时返回空串。
// best-effort：LLM 失败或租户未配模型时降级规则版，不阻断审查主链路。
func (r *Runner) buildDecisionReport(ctx context.Context, task *storage.Task,
	pr *plugin.PRContext, out *plugin.WorkflowOutput, knobs taskKnobs) string {

	// #375：失租/协作中止后的收尾不再生成决策简报——LLM 调用白做（旧执行体
	// 产物会被围栏丢弃），且只会以 decision_brief_degraded 噪声收场。
	if cause := decisionBriefSkipCause(r, ctx, task); cause != "" {
		if r.Log != nil {
			r.Log.Info("argus.runner.decision_brief_skipped", "task", task.ID, "cause", cause)
		}
		return ""
	}
	mode := reportmode.Resolve(knobs.reportMode, r.Cfg.ReportMode)
	if mode != reportmode.Simple && mode != reportmode.Both {
		return ""
	}
	var fs []domain.Finding
	if out.Merged != nil {
		fs = out.Merged.Findings
	}
	critical, high, medium, low := severityCounts(fs)
	baseConclusion := decisionConclusion(out.Verdict, critical, high, len(fs), knobs.advisory)
	ci := applyDecisionCIPolicy(baseConclusion, pr.CIStatus, knobs.decisionCIPolicy)
	conclusion := ci.Conclusion

	var b strings.Builder
	fmt.Fprintf(&b, "## 📋 合入决策简报\n\n")
	// #217 PR 状态标注：opened/空且非草稿时为空（既有头行零漂移）。
	stateSuffix := ""
	if lbl := reportview.PRStateLabel(pr.State, pr.Draft); lbl != "" {
		stateSuffix = "｜状态：" + lbl
	}
	fmt.Fprintf(&b, "> 结论：**%s**｜流水线：%s%s｜意见：critical %d · high %d · medium %d · low %d（共 %d 条）｜head=%s｜task=%s\n\n",
		conclusion, ci.Label, stateSuffix, critical, high, medium, low, len(fs), shortSHA(pr.HeadSHA), task.ID)
	if ci.HeadlineOverride != "" {
		b.WriteString(ci.HeadlineOverride)
	} else {
		b.WriteString(decisionHeadline(out.Verdict, critical, high, medium, low, knobs.advisory))
		if ci.Reason != "" {
			fmt.Fprintf(&b, "> ⚠️ %s\n\n", ci.Reason)
		}
	}
	if note := reportview.PRMergeNote(pr.MergeStatus); note != "" {
		fmt.Fprintf(&b, "> ⚠️ %s\n\n", note)
	}
	fmt.Fprintf(&b, "> 结论图例：**Go**=无未解决高危意见可合入 · **有条件 Go**=可合入但须完成必做清单（仅 critical/high）· **No-Go**=存在严重阻断缺陷或裁决要求修改，禁止合入\n\n")

	bundle := r.modelBundle(ctx)
	var brief string
	var err error
	if bundle == nil || bundle.LLM == nil {
		err = fmt.Errorf("未配置可用 LLM 模型")
	} else {
		brief, err = (&writing.Service{LLM: bundle.LLM}).DecisionBrief(ctx, writing.DecisionInput{
			Title:       pr.Title,
			Description: pr.Body,
			Verdict:     out.Verdict,
			CIStatus:    decisionCILlmStatus(pr.CIStatus),
			Findings:    fs,
		})
	}
	if err != nil {
		if r.Log != nil {
			r.Log.Warn("argus.runner.decision_brief_degraded", "task", task.ID,
				"error", err.Error(), "mode", mode)
		}
		b.WriteString("### 风险摘要\n\n")
		if ci.Failing {
			fmt.Fprintf(&b, "- 流水线：%s（CI 失败，请先确认流水线兜底）\n", ci.Label)
		}
		if len(fs) == 0 {
			b.WriteString(decisionNoFindings + "\n")
		} else if mode == reportmode.Simple {
			fmt.Fprintf(&b, "- critical=%d high=%d medium=%d low=%d —— 完整逐条明细请前往 Argus 控制台任务详情查看\n",
				critical, high, medium, low)
		} else {
			fmt.Fprintf(&b, "- critical=%d high=%d medium=%d low=%d —— 逐条见下方深度报告与行内意见\n",
				critical, high, medium, low)
		}
		if critical == 0 && high == 0 {
			note := "无阻断项，本次无 critical/high 级意见"
			if out.Verdict == "request_changes" {
				note = "裁决要求修改，无 critical/high 级意见"
			}
			if mode == reportmode.Simple {
				fmt.Fprintf(&b, "\n### 必做清单\n\n（简报生成降级：%s；完整明细见 Argus 控制台）\n", note)
			} else {
				fmt.Fprintf(&b, "\n### 必做清单\n\n（简报生成降级：%s；逐条见下方深度报告）\n", note)
			}
		} else if mode == reportmode.Simple {
			b.WriteString("\n### 必做清单\n\n（简报生成降级：请前往 Argus 控制台任务详情逐条核对意见）\n")
		} else {
			b.WriteString("\n### 必做清单\n\n（简报生成降级：请按深度报告逐条核对）\n")
		}
		return ensureDecisionCIChecklist(b.String(), ci)
	}
	finalBrief := ensureDecisionChecklist(brief, fs)
	finalBrief = ensureRequestChangesChecklist(finalBrief, out.Verdict, critical, high)
	finalBrief = ensureDecisionCIChecklist(finalBrief, ci)
	b.WriteString(strings.TrimRight(finalBrief, "\n"))
	b.WriteString("\n")
	return b.String()
}

// decisionBriefSkipCause 决策简报跳过原因：已取消/中止按 ctx cause 标签；ctx
// 未取消但执行租约已失（续期器尚未触发协作中止的窗口）同样跳过（#375）。
func decisionBriefSkipCause(r *Runner, ctx context.Context, task *storage.Task) string {
	if cause := abortCause(ctx); cause != "" {
		return cause
	}
	if leaseLost(r, ctx, task) {
		return causeExecLeaseLost
	}
	return ""
}

// decisionChecklistMax 规则派生清单条数上限（决策面只列前若干条高危项）。
const decisionChecklistMax = 8

// decisionChecklistPlaceholder 判定必做清单节是否为「空/占位」形态：LLM 在
// 无 critical/high 时写「（无阻断项）」（2026-12-10 43 实弹；#202 后这是
// 0 高危 MR 的正确形态——medium/low 不再列入必做）。
func decisionChecklistPlaceholder(body string) bool {
	s := strings.TrimSpace(body)
	if s == "" {
		return true
	}
	for _, p := range []string{"（无阻断项）", "(无阻断项)", "（无）", "(无)", "无阻断项"} {
		if strings.HasPrefix(s, p) {
			return true
		}
	}
	return false
}

// isBlockingSeverity 必做清单只收阻断级（critical/high）（#202）。
func isBlockingSeverity(sev string) bool {
	s := strings.ToLower(strings.TrimSpace(sev))
	return s == "critical" || s == "high"
}

// deriveDecisionChecklist 规则派生必做清单：仅取阻断级（critical/high）意见，
// 按 critical→high 取前 limit 条，行格式 `- [severity] file:line — 摘要`；
// 无阻断级意见返回空串（medium/low 仅建议归风险摘要，不进必做）。清单项必须
// 可复算（同结论段纪律），不依赖生成模型。
func deriveDecisionChecklist(fs []domain.Finding, limit int) string {
	rank := map[string]int{"critical": 0, "high": 1}
	var blocking []domain.Finding
	for _, f := range fs {
		if isBlockingSeverity(f.Severity) {
			blocking = append(blocking, f)
		}
	}
	if len(blocking) == 0 {
		return ""
	}
	sort.SliceStable(blocking, func(i, j int) bool {
		return rank[strings.ToLower(strings.TrimSpace(blocking[i].Severity))] <
			rank[strings.ToLower(strings.TrimSpace(blocking[j].Severity))]
	})
	var b strings.Builder
	for i, f := range blocking {
		if i >= limit {
			break
		}
		sev := strings.ToLower(strings.TrimSpace(f.Severity))
		summary := strings.TrimSpace(f.Comment)
		if runes := []rune(summary); len(runes) > 100 {
			summary = string(runes[:97]) + "..."
		}
		fmt.Fprintf(&b, "- [%s] %s:%d — %s\n", sev, f.File, f.Line, summary)
	}
	return b.String()
}

// ensureDecisionChecklist 必做清单确定性兜底：清单空/占位且存在阻断级
// （critical/high）意见 → 用规则派生（保证「有条件 Go」与「必做清单非空」
// 语义一致）；无阻断级意见（medium/low 仅建议）时占位原样保留（「（无阻断项）」
// 是正确形态）。清单已有实质内容、无该节、或无意见时原样返回。
func ensureDecisionChecklist(brief string, fs []domain.Finding) string {
	const heading = "### 必做清单"
	idx := strings.Index(brief, heading)
	if idx < 0 || len(fs) == 0 {
		return brief
	}
	bodyStart := idx + len(heading)
	// 清单节边界：下一个 "\n### " 标题（简报严格要求三段，仍防御额外节）。
	rest := brief[bodyStart:]
	bodyEnd := len(rest)
	if next := strings.Index(rest, "\n### "); next >= 0 {
		bodyEnd = next
	}
	if !decisionChecklistPlaceholder(rest[:bodyEnd]) {
		return brief
	}
	derived := deriveDecisionChecklist(fs, decisionChecklistMax)
	if derived == "" {
		return brief
	}
	var b strings.Builder
	b.WriteString(brief[:bodyStart])
	b.WriteString("\n\n（生成模型未给出清单，按阻断级意见规则派生）\n")
	b.WriteString(derived)
	b.WriteString(rest[bodyEnd:])
	return b.String()
}

// decisionRequestChangesNote 裁决要求修改但无 critical/high 时的必做清单替身：
// 必做清单只收阻断级（critical/high），而 request_changes 仍是阻断裁决——
// 用明确的裁决说明替代「（无阻断项）」，避免「阻断 + 无阻断项」自相矛盾
// （MR#876 实弹：需求复核 R5.1 未达标 verdict=request_changes、findings 仅 1 medium）。
const decisionRequestChangesNote = "（裁决要求修改：无 critical/high 级意见，逐条修改项见行内意见与深度报告）"

// ensureRequestChangesChecklist request_changes 且无阻断级意见时，把必做清单
// 占位替换为裁决要求修改说明；其他形态（有阻断级/非 request_changes/清单已
// 有实质内容/无该节）原样返回。
func ensureRequestChangesChecklist(brief, verdict string, critical, high int) string {
	if verdict != "request_changes" || critical > 0 || high > 0 {
		return brief
	}
	const heading = "### 必做清单"
	idx := strings.Index(brief, heading)
	if idx < 0 {
		return brief
	}
	bodyStart := idx + len(heading)
	rest := brief[bodyStart:]
	bodyEnd := len(rest)
	if next := strings.Index(rest, "\n### "); next >= 0 {
		bodyEnd = next
	}
	if !decisionChecklistPlaceholder(rest[:bodyEnd]) {
		return brief
	}
	var b strings.Builder
	b.WriteString(brief[:bodyStart])
	b.WriteString("\n\n" + decisionRequestChangesNote + "\n")
	b.WriteString(rest[bodyEnd:])
	return b.String()
}

// shortSHA head 截短（简报头展示用；空安全）。
func shortSHA(sha string) string {
	if len(sha) > 12 {
		return sha[:12]
	}
	return sha
}
