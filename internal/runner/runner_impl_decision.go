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

// decisionConclusion 规则结论：verdict 主判 + critical/high 计数联动。
//   - request_changes 或存在任意 critical 意见 → No-Go（禁止合入）
//   - approve 且无 critical/high → Go
//   - 其余（comment / approve 但有 high）→ 有条件 Go
func decisionConclusion(verdict string, critical, high int) string {
	switch {
	case verdict == "request_changes" || critical > 0:
		return DecisionNoGo
	case verdict == "approve" && critical == 0 && high == 0:
		return DecisionGo
	default:
		return DecisionCondGo
	}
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
	conclusion := decisionConclusion(out.Verdict, critical, high)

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
