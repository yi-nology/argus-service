package reportview

import (
	"strings"
	"testing"
)

func TestExecutionModeLineBotSummary(t *testing.T) {
	if line := executionModeLine(Report{}); line != "" {
		t.Fatalf("empty report should render nothing, got %q", line)
	}
	line := executionModeLine(Report{BotSummary: "go@v1（correctness，blocking）"})
	if !strings.Contains(line, "审查 Bot：") || !strings.Contains(line, "go@v1") {
		t.Fatalf("bot line=%q", line)
	}
	both := executionModeLine(Report{ExecutionMode: "delegated", Harness: "codex", BotSummary: "sec@v2"})
	if !strings.Contains(both, "执行引擎：codex（delegated）") || !strings.Contains(both, "审查 Bot：sec@v2") {
		t.Fatalf("both lines=%q", both)
	}
	if !strings.Contains(both, "\n") {
		t.Fatalf("lines should be separated: %q", both)
	}
}
