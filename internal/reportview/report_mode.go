package reportview

import (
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
	if summary := strings.TrimSpace(r.BotSummary); summary != "" {
		lines = append(lines, "> 审查 Bot："+fence.EscapeUntrusted(summary))
	}
	return strings.Join(lines, "\n")
}
