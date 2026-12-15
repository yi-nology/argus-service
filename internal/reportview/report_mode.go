package reportview

import (
	"fmt"
	"strings"

	"github.com/oagentkit/guardx/fence"
)

// executionModeLine 执行引擎与审查 Bot 标签（V11 B3 / V12-b）；空返回空。
func executionModeLine(r Report) string {
	lines := make([]string, 0, 2)
	if r.ExecutionMode == "delegated" {
		name := strings.TrimSpace(r.Harness)
		if name == "" {
			name = "unknown"
		}
		lines = append(lines, "> 执行引擎："+fence.EscapeUntrusted(name)+"（delegated）")
	}
	if w := r.Workflow; w != nil {
		parts := make([]string, 0, len(w.Steps))
		for _, st := range w.Steps {
			line := fmt.Sprintf("%s=%s@v%d（%s，%d", st.ID, st.Bot, st.Version, st.Status, st.Findings)
			if st.TokensUsed > 0 {
				line += fmt.Sprintf("，%d tok", st.TokensUsed)
			}
			if st.CostUSD > 0 {
				// V13-c 报告成本分解：步骤成本（0 = 未计价/未归因，不渲染）。
				line += fmt.Sprintf("，≈$%.4f", st.CostUSD)
			}
			if st.Delegated {
				line += "，delegated"
			}
			parts = append(parts, line+"）")
		}
		lines = append(lines, fmt.Sprintf("> 工作流：%s@v%d（%d 步：%s）",
			fence.EscapeUntrusted(w.Slug), w.Version, len(w.Steps), fence.EscapeUntrusted(strings.Join(parts, "、"))))
		return strings.Join(lines, "\n")
	}
	if summary := strings.TrimSpace(r.BotSummary); summary != "" {
		lines = append(lines, "> 审查 Bot："+fence.EscapeUntrusted(summary))
	}
	return strings.Join(lines, "\n")
}
