// runner_decision_ci.go —— 合入决策简报的 CI/流水线状态策略（#215）。
//
// 规则口径（不依赖生成模型）：
//   - display（默认）：头部显式展示流水线状态，结论/头口径零漂移；
//   - degrade：CI failure/error 时结论至少降为「有条件 Go」并在头部标注原因；
//   - block：CI failure/error 时直接 No-Go（阻断）。
//
// 平台无 CI 能力/未取到（空值或未知态）永不触发策略，不阻塞审查。
package runner

import (
	"fmt"
	"strings"

	"github.com/yi-nology/argus/internal/reposettings"
	"github.com/yi-nology/argus/internal/storage"
)

const decisionCINotAvailable = "— 未取到"

// decisionCIResult CI 状态对决策简报的规则化影响。
type decisionCIResult struct {
	Policy           string
	Label            string
	Failing          bool
	Conclusion       string
	Reason           string
	HeadlineOverride string
}

// decisionCILabel 决策简报流水线状态短标签（复用深度报告词表，空/未知落「— 未取到」）。
func decisionCILabel(status string) string {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "success":
		return "✅ CI 通过"
	case "failure", "error":
		return "❌ CI 失败"
	case "canceled":
		return "⏹ CI 已取消"
	case storage.StatusPending, storage.StatusRunning:
		return "⏳ CI 进行中"
	default:
		return decisionCINotAvailable
	}
}

// decisionCILlmStatus 传给简报 LLM 的流水线文本：未取到/未知返回空（提示词零漂移）。
func decisionCILlmStatus(status string) string {
	label := decisionCILabel(status)
	if label == decisionCINotAvailable {
		return ""
	}
	return label
}

func decisionCIFailing(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "failure", "error":
		return true
	default:
		return false
	}
}

func resolveDecisionCIPolicy(policy string) string {
	if reposettings.IsValidDecisionCIPolicy(policy) {
		return policy
	}
	return reposettings.DecisionCIPolicyDefault
}

// applyDecisionCIPolicy 在规则结论基础上套用 CI 策略；display/非失败/未取到保持原结论。
func applyDecisionCIPolicy(baseConclusion, ciStatus, policy string) decisionCIResult {
	p := resolveDecisionCIPolicy(policy)
	r := decisionCIResult{
		Policy:     p,
		Label:      decisionCILabel(ciStatus),
		Failing:    decisionCIFailing(ciStatus),
		Conclusion: baseConclusion,
	}
	if !r.Failing || p == reposettings.DecisionCIPolicyDisplay {
		return r
	}
	switch p {
	case reposettings.DecisionCIPolicyBlock:
		r.Conclusion = DecisionNoGo
		r.Reason = fmt.Sprintf("按决策 CI 策略 block：流水线 %s，直接 No-Go", r.Label)
		r.HeadlineOverride = fmt.Sprintf("> 合入判定：**阻断**（CI 失败：按策略直接 No-Go）｜流水线：%s\n\n", r.Label)
	case reposettings.DecisionCIPolicyDegrade:
		switch baseConclusion {
		case DecisionGo:
			r.Conclusion = DecisionCondGo
			r.Reason = fmt.Sprintf("按决策 CI 策略 degrade：流水线 %s，结论由 Go 降为有条件 Go", r.Label)
			r.HeadlineOverride = fmt.Sprintf("> 合入判定：**有条件 Go**（CI 失败，按策略降级：须先修复流水线）｜流水线：%s\n\n", r.Label)
		case DecisionCondGo:
			r.Reason = fmt.Sprintf("按决策 CI 策略 degrade：流水线 %s，结论保持有条件 Go", r.Label)
		default:
			r.Reason = fmt.Sprintf("按决策 CI 策略 degrade：流水线 %s，结论已为 No-Go", r.Label)
		}
	}
	return r
}

// ensureDecisionCIChecklist 把 CI 修复项并入必做清单（degrade/block 且 CI 失败时）：
// LLM 在无 critical/high 时输出「（无阻断项）」，与降级/阻断结论矛盾——此处以
// 规则派生项替换占位/前置到实质清单，保证结论与清单一致。
func ensureDecisionCIChecklist(brief string, ci decisionCIResult) string {
	if !ci.Failing || ci.Policy == reposettings.DecisionCIPolicyDisplay {
		return brief
	}
	var item string
	switch ci.Policy {
	case reposettings.DecisionCIPolicyBlock:
		item = fmt.Sprintf("- [CI] 修复流水线失败状态（当前 %s）后再合入（决策 CI 策略 block：CI 失败直接 No-Go）", ci.Label)
	case reposettings.DecisionCIPolicyDegrade:
		item = fmt.Sprintf("- [CI] 修复流水线失败状态（当前 %s）后再合入（决策 CI 策略 degrade：至少为有条件 Go）", ci.Label)
	default:
		return brief
	}
	const heading = "### 必做清单"
	idx := strings.Index(brief, heading)
	if idx < 0 {
		return strings.TrimRight(brief, "\n") + "\n\n" + heading + "\n" + item + "\n"
	}
	bodyStart := idx + len(heading)
	rest := brief[bodyStart:]
	bodyEnd := len(rest)
	if next := strings.Index(rest, "\n### "); next >= 0 {
		bodyEnd = next
	}
	body := rest[:bodyEnd]
	if decisionChecklistPlaceholder(body) || strings.Contains(body, "简报生成降级：无阻断项") {
		return brief[:bodyStart] + "\n\n" + item + "\n" + rest[bodyEnd:]
	}
	if strings.Contains(body, "[CI]") {
		return brief
	}
	cleaned := strings.TrimLeft(body, "\n")
	return brief[:bodyStart] + "\n\n" + item + "\n" + cleaned + rest[bodyEnd:]
}
