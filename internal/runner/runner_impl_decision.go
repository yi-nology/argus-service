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
	"strings"

	"github.com/yi-nology/argus/internal/domain"
	"github.com/yi-nology/argus/internal/plugin"
	"github.com/yi-nology/argus/internal/reportmode"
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

// decisionConclusion 规则结论：verdict 主判 + high 计数联动。
//   - request_changes → No-Go（审查裁决已要求修改）
//   - approve 且无 high → Go
//   - 其余（comment / approve 但有 high）→ 有条件 Go
func decisionConclusion(verdict string, high int) string {
	switch {
	case verdict == "request_changes":
		return DecisionNoGo
	case verdict == "approve" && high == 0:
		return DecisionGo
	default:
		return DecisionCondGo
	}
}

// severityCounts 三档计数（词表外 severity 归 low 口径统计）。
func severityCounts(fs []domain.Finding) (high, medium, low int) {
	for _, f := range fs {
		switch strings.ToLower(strings.TrimSpace(f.Severity)) {
		case "high":
			high++
		case "medium":
			medium++
		default:
			low++
		}
	}
	return high, medium, low
}

// buildDecisionReport 决策简报全文（含结论段）；mode 不需要时返回空串。
// best-effort：LLM 失败降级规则版，内部错误不外抛（增强面不阻断审查）。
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
	high, medium, low := severityCounts(fs)
	conclusion := decisionConclusion(out.Verdict, high)

	var b strings.Builder
	fmt.Fprintf(&b, "## 📋 合入决策简报\n\n")
	fmt.Fprintf(&b, "> 结论：**%s**｜意见：high %d · medium %d · low %d（共 %d 条）｜head=%s｜task=%s\n\n",
		conclusion, high, medium, low, len(fs), shortSHA(pr.HeadSHA), task.ID)
	fmt.Fprintf(&b, "> 结论图例：**Go**=无未解决意见可合入 · **有条件 Go**=可合入但须完成必做清单 · **No-Go**=审查裁决要求修改，禁止合入\n\n")

	brief, err := (&writing.Service{LLM: r.LLM}).DecisionBrief(ctx, writing.DecisionInput{
		Title:       pr.Title,
		Description: pr.Body,
		Verdict:     out.Verdict,
		Findings:    fs,
	})
	if err != nil {
		if r.Log != nil {
			r.Log.Warn("argus.runner.decision_brief_degraded", "task", task.ID,
				"error", err.Error(), "mode", mode)
		}
		b.WriteString("### 风险摘要\n\n")
		if len(fs) == 0 {
			b.WriteString(decisionNoFindings + "\n")
		} else {
			fmt.Fprintf(&b, "- high=%d medium=%d low=%d —— 逐条见下方深度报告与行内意见\n",
				high, medium, low)
		}
		b.WriteString("\n### 必做清单\n\n（简报生成降级：请按深度报告逐条核对）\n")
		return b.String()
	}
	b.WriteString(strings.TrimRight(brief, "\n"))
	b.WriteString("\n")
	return b.String()
}

// shortSHA head 截短（简报头展示用；空安全）。
func shortSHA(sha string) string {
	if len(sha) > 12 {
		return sha[:12]
	}
	return sha
}
