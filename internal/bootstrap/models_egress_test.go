// models_egress_test.go —— 出站审计壳的预算穿透测试（v8.10.2 回归锚点）。

package bootstrap

import (
	"context"
	"testing"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
	"github.com/oagentkit/llm"
	"github.com/oekit/logx"

	"github.com/yi-nology/argus/internal/llmnoop"
)

// fakeBudgetGen 内层真身替身：预算语义对齐 llm.Client（WithBudget 浅拷贝共享
// 记账器，UsedTokens 读绑定预算）。
type fakeBudgetGen struct {
	budget llm.TokenAccountant
}

func (f *fakeBudgetGen) Generate(context.Context, string, []*schema.Message) (*schema.Message, error) {
	return nil, nil
}

func (f *fakeBudgetGen) GenerateJSON(context.Context, string, []*schema.Message, any) error {
	return nil
}

func (f *fakeBudgetGen) UsedTokens() int {
	if f.budget == nil {
		return 0
	}
	return f.budget.Used()
}

func (f *fakeBudgetGen) RawModel() model.BaseChatModel { return nil }

func (f *fakeBudgetGen) WithBudget(b llm.TokenAccountant) llm.Generator {
	c := *f
	c.budget = b
	return &c
}

func (f *fakeBudgetGen) BoundBudget() llm.TokenAccountant { return f.budget }

// 回归锚点（v8.10.2 实测：四任务报告尾/task_done tokens 全 0）：egress 壳的
// WithBudget 必须穿透到内层，UsedTokens 读到同一预算累计器。
func TestEgressAuditGenBudgetPassThrough(t *testing.T) {
	inner := &fakeBudgetGen{}
	g := wrapEgressAudit(inner, logx.Nop())

	bi, ok := g.(llm.BudgetInjector)
	if !ok {
		t.Fatalf("审计壳必须实现 llm.BudgetInjector，got %T", g)
	}
	budget := llm.NewBudget(10000)
	bound := bi.WithBudget(budget)

	// 预算绑定后仍是审计壳（出站掩码审计不能因绑定丢失）。
	if _, ok := bound.(egressAuditGen); !ok {
		t.Fatalf("WithBudget 返回值应仍是 egressAuditGen，got %T", bound)
	}
	// 预算绑定到了内层真身（BoundBudget 穿透可见）。
	if got := bound.(egressAuditGen).BoundBudget(); got != llm.TokenAccountant(budget) {
		t.Fatalf("预算应绑定到内层真身，got %v", got)
	}
	// 计数穿透：共享记账器加一笔，壳上读数可见。
	budget.Add(500)
	if got := bound.UsedTokens(); got != 500 {
		t.Fatalf("UsedTokens 应透过壳读预算累计，want 500 got %d", got)
	}
}

// 内层无 BudgetInjector（llmnoop 占位桩）时 WithBudget 保持原壳：不 panic、不换壳。
func TestEgressAuditGenWithBudgetNoInjector(t *testing.T) {
	g := wrapEgressAudit(llmnoop.Generator{}, logx.Nop())
	bi, ok := g.(llm.BudgetInjector)
	if !ok {
		t.Fatal("壳恒实现 BudgetInjector")
	}
	bound := bi.WithBudget(llm.NewBudget(1000))
	if _, ok := bound.(egressAuditGen); !ok {
		t.Fatalf("内层不支持注入时应返回原壳，got %T", bound)
	}
}

// inner 为 nil 的空壳：WithBudget/BoundBudget 均不 panic。
func TestEgressAuditGenNilInner(t *testing.T) {
	g := egressAuditGen{log: logx.Nop()}
	if got := g.WithBudget(llm.NewBudget(10)); got == nil {
		t.Fatal("nil inner 的 WithBudget 不应返回 nil")
	}
	if got := g.BoundBudget(); got != nil {
		t.Fatalf("nil inner 的 BoundBudget 应返回 nil，got %v", got)
	}
}
