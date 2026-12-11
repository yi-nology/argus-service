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

// decisionConclusion 规则结论：verdict 主判 + critical/high/意见总数联动。
//   - request_changes 或存在任意 critical 意见 → No-Go（禁止合入）
//   - approve 且无 critical/high → Go
//   - comment 且零意见 → Go（图例「有条件 Go=须完成必做清单」要求清单存在，
//     零意见时无可列清单，归 Go 才是与图例自洽的可复算判定——2026-12-10
//     43 实弹 run2「有条件 Go+（无阻断项）」措辞张力的规则侧修正）
//   - 其余（comment 有意见 / approve 但有 high）→ 有条件 Go
//
// advisory（ReviewPolicy 绑定层 #16 后半批次 4）：true=整任务降级 advisory，
// findings 只作参考不阻断裁决——跳过 No-Go 分支，最高结论 CondGo。
func decisionConclusion(verdict string, critical, high, total int, advisory bool) string {
	switch {
	case advisory:
		// advisory 语义：意见不阻断。零意见 Go；有意见 CondGo（清单可复算）。
		if total == 0 {
			return DecisionGo
		}
		return DecisionCondGo
	case verdict == "request_changes" || critical > 0:
		return DecisionNoGo
	case verdict == "approve" && critical == 0 && high == 0:
		return DecisionGo
	case verdict == "comment" && total == 0:
		return DecisionGo
	default:
		return DecisionCondGo
	}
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

	mode := reportmode.Resolve(knobs.reportMode, r.Cfg.ReportMode)
	if mode != reportmode.Simple && mode != reportmode.Both {
		return ""
	}
	var fs []domain.Finding
	if out.Merged != nil {
		fs = out.Merged.Findings
	}
	critical, high, medium, low := severityCounts(fs)
	conclusion := decisionConclusion(out.Verdict, critical, high, len(fs), knobs.advisory)

	var b strings.Builder
	fmt.Fprintf(&b, "## 📋 合入决策简报\n\n")
	fmt.Fprintf(&b, "> 结论：**%s**｜意见：critical %d · high %d · medium %d · low %d（共 %d 条）｜head=%s｜task=%s\n\n",
		conclusion, critical, high, medium, low, len(fs), shortSHA(pr.HeadSHA), task.ID)
	fmt.Fprintf(&b, "> 结论图例：**Go**=无未解决高危意见可合入 · **有条件 Go**=可合入但须完成必做清单 · **No-Go**=存在严重阻断缺陷或裁决要求修改，禁止合入\n\n")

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
			Findings:    fs,
		})
	}
	if err != nil {
		if r.Log != nil {
			r.Log.Warn("argus.runner.decision_brief_degraded", "task", task.ID,
				"error", err.Error(), "mode", mode)
		}
		b.WriteString("### 风险摘要\n\n")
		if len(fs) == 0 {
			b.WriteString(decisionNoFindings + "\n")
		} else if mode == reportmode.Simple {
			fmt.Fprintf(&b, "- critical=%d high=%d medium=%d low=%d —— 完整逐条明细请前往 Argus 控制台任务详情查看\n",
				critical, high, medium, low)
		} else {
			fmt.Fprintf(&b, "- critical=%d high=%d medium=%d low=%d —— 逐条见下方深度报告与行内意见\n",
				critical, high, medium, low)
		}
		if mode == reportmode.Simple {
			b.WriteString("\n### 必做清单\n\n（简报生成降级：请前往 Argus 控制台任务详情逐条核对意见）\n")
		} else {
			b.WriteString("\n### 必做清单\n\n（简报生成降级：请按深度报告逐条核对）\n")
		}
		return b.String()
	}
	b.WriteString(strings.TrimRight(ensureDecisionChecklist(brief, fs), "\n"))
	b.WriteString("\n")
	return b.String()
}

// decisionChecklistMax 规则派生清单条数上限（决策面只列前若干条高危项）。
const decisionChecklistMax = 8

// decisionChecklistPlaceholder 判定必做清单节是否为「空/占位」形态：LLM 在
// 无 critical/high 时常写「（无阻断项）」，即使存在 medium 意见——这与图例
// 「有条件 Go=可合入但须完成必做清单」自相矛盾（2026-12-10 43 实弹）。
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

// deriveDecisionChecklist 规则派生必做清单：按 severity 降序（critical→
// high→medium→low）取前 limit 条意见，行格式 `- [severity] file:line — 摘要`。
// 清单项必须可复算（同结论段纪律），不依赖生成模型。
func deriveDecisionChecklist(fs []domain.Finding, limit int) string {
	rank := map[string]int{"critical": 0, "high": 1, "medium": 2, "low": 3}
	ordered := make([]domain.Finding, len(fs))
	copy(ordered, fs)
	rankOf := func(f domain.Finding) int {
		if r, ok := rank[strings.ToLower(strings.TrimSpace(f.Severity))]; ok {
			return r
		}
		return 3
	}
	sort.SliceStable(ordered, func(i, j int) bool { return rankOf(ordered[i]) < rankOf(ordered[j]) })
	var b strings.Builder
	for i, f := range ordered {
		if i >= limit {
			break
		}
		sev := strings.ToLower(strings.TrimSpace(f.Severity))
		if sev == "" {
			sev = "low"
		}
		summary := strings.TrimSpace(f.Comment)
		if runes := []rune(summary); len(runes) > 100 {
			summary = string(runes[:97]) + "..."
		}
		fmt.Fprintf(&b, "- [%s] %s:%d — %s\n", sev, f.File, f.Line, summary)
	}
	return b.String()
}

// ensureDecisionChecklist 必做清单确定性兜底：清单空/占位且存在意见 → 用规则
// 从意见派生（保证「有条件 Go」与「必做清单非空」语义一致）。清单已有实质
// 内容、无该节、或无意见时原样返回。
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
	var b strings.Builder
	b.WriteString(brief[:bodyStart])
	b.WriteString("\n\n（生成模型未给出清单，按意见规则派生）\n")
	b.WriteString(deriveDecisionChecklist(fs, decisionChecklistMax))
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
