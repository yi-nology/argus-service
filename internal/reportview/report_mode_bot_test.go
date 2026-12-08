package reportview

import (
	"strings"
	"testing"

	"github.com/yi-nology/argus/internal/plugin"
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

func TestExecutionModeLineWorkflow(t *testing.T) {
	line := executionModeLine(Report{Workflow: &plugin.WorkflowRunSummary{
		Slug: "wf-deep", Version: 2,
		Steps: []plugin.WorkflowStepSummary{
			{ID: "base", Bot: "go-expert", Version: 4, Status: "completed", Findings: 3},
			{ID: "cross", Bot: "reviewer", Version: 1, Status: "completed", Findings: 1},
		},
	}, BotSummary: "workflow:wf-deep@v2（不应重复渲染）"})
	if strings.Contains(line, "审查 Bot：") {
		t.Fatalf("workflow should suppress BotSummary line: %q", line)
	}
	if !strings.Contains(line, "> 工作流：wf-deep@v2（2 步：") ||
		!strings.Contains(line, "base=go-expert@v4（completed，3）") {
		t.Fatalf("workflow line=%q", line)
	}
}
