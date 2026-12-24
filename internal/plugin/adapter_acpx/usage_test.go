// usage_test.go —— #323 回归：acpx legacy findings 路径也要回报 Usage 并扣减
// 任务预算；envelope 路径不重复记账；零用量不得冒充 reported=true。

package adapter_acpx

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/oagentkit/llm"
	"github.com/oagentkit/tools/acpx"

	"github.com/yi-nology/argus/internal/plugin"
)

func TestInvokeLegacyPathReportsUsageAndBillsBudget(t *testing.T) {
	sa := &stubAgent{
		name: "stub",
		text: `[{"file":"main.go","line":1,"severity":"low","comment":"x"}]`,
		usage: acpx.Usage{
			InputTokens: 120, OutputTokens: 30, CostUSD: 0.01,
		},
	}
	p := newTestPlugin(t, sa)
	budget := llm.NewBudget(100000)
	task := reviewTask()
	task.Budget = budget

	res, err := p.Invoke(context.Background(), task)
	if err != nil {
		t.Fatal(err)
	}
	if res.Usage == nil || !res.Usage.Reported || res.Usage.InputTokens != 120 || res.Usage.OutputTokens != 30 {
		t.Fatalf("legacy 路径应回报 Usage: %+v", res.Usage)
	}
	if got := budget.Used(); got != 150 {
		t.Fatalf("legacy 路径应扣减预算 150，实际 %d", got)
	}
}

func TestInvokeLegacyPathZeroUsageNotReported(t *testing.T) {
	sa := &stubAgent{name: "stub", text: "[]"}
	p := newTestPlugin(t, sa)
	budget := llm.NewBudget(100000)
	task := reviewTask()
	task.Budget = budget

	res, err := p.Invoke(context.Background(), task)
	if err != nil {
		t.Fatal(err)
	}
	if res.Usage != nil {
		t.Fatalf("CLI 未报用量不得冒充 reported=true: %+v", res.Usage)
	}
	if got := budget.Used(); got != 0 {
		t.Fatalf("零用量不应扣预算，实际 %d", got)
	}
}

func TestInvokeEnvelopePathBillsOnce(t *testing.T) {
	out := plugin.HarnessOutput{
		SchemaVersion: plugin.HarnessSchemaV1,
		Status:        plugin.StatusCompleted,
		Usage:         &plugin.HarnessUsage{Reported: true, InputTokens: 10, OutputTokens: 5},
	}
	raw, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	sa := &stubAgent{name: "stub", text: string(raw),
		usage: acpx.Usage{InputTokens: 999, OutputTokens: 1}}
	p := newTestPlugin(t, sa)
	budget := llm.NewBudget(100000)
	task := reviewTask()
	task.Budget = budget

	if _, err := p.Invoke(context.Background(), task); err != nil {
		t.Fatal(err)
	}
	if got := budget.Used(); got != 15 {
		t.Fatalf("envelope 路径只应记 envelope 用量 15（不得再记 legacy），实际 %d", got)
	}
}
