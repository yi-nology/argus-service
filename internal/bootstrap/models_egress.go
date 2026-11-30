// models_egress.go —— T7：LLM 出站掩码 + 哈希审计的 Generate 包装。
package bootstrap

import (
	"context"
	"errors"
	"strings"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
	"github.com/oagentkit/llm"
	"github.com/oekit/logx"

	"github.com/yi-nology/argus/internal/egress"
)

// egressAuditGen 包装 llm.Generator：出站前对**审计副本** MaskCredentials +
// AuditLLM（哈希清单，零原文）。不改传给模型的内容（DataFence 语义不变）。
type egressAuditGen struct {
	inner llm.Generator
	log   logx.Logger
}

func (g egressAuditGen) audit(stage string, msgs []*schema.Message) {
	if g.inner == nil {
		return
	}
	var b strings.Builder
	for _, m := range msgs {
		if m != nil {
			b.WriteString(m.Content)
			b.WriteByte('\n')
		}
	}
	egress.AuditLLM(g.log, stage, []byte(egress.MaskCredentials(b.String())))
}

func (g egressAuditGen) Generate(ctx context.Context, stage string, msgs []*schema.Message) (*schema.Message, error) {
	if g.inner == nil {
		return nil, errors.New("llm: generator not ready")
	}
	g.audit(stage, msgs)
	return g.inner.Generate(ctx, stage, msgs)
}

func (g egressAuditGen) GenerateJSON(ctx context.Context, stage string, msgs []*schema.Message, out any) error {
	if g.inner == nil {
		return errors.New("llm: generator not ready")
	}
	g.audit(stage, msgs)
	return g.inner.GenerateJSON(ctx, stage, msgs, out)
}

func (g egressAuditGen) UsedTokens() int {
	if g.inner == nil {
		return 0
	}
	return g.inner.UsedTokens()
}

func (g egressAuditGen) RawModel() model.BaseChatModel {
	if g.inner == nil {
		return nil
	}
	return g.inner.RawModel()
}

// WithBudget 预算注入穿透（llm.BudgetInjector）：审计壳不能吞预算绑定——壳不实现
// 该接口时 buildWorkflow 的断言静默失败，报告尾/task_done/统计面 tokens 恒 0
// （v8.10.2 实测四任务全 0，usage_events 另账却有实销）。返回仍是审计壳。
func (g egressAuditGen) WithBudget(b llm.TokenAccountant) llm.Generator {
	if g.inner == nil {
		return g
	}
	bi, ok := g.inner.(llm.BudgetInjector)
	if !ok {
		return g
	}
	return egressAuditGen{inner: bi.WithBudget(b), log: g.log}
}

// BoundBudget 预算累计器穿透（llm.BudgetHolder）：StageRouter 聚合按记账器身份
// 去重需要透过外壳看到内层绑定；内层无绑定返回 nil。
func (g egressAuditGen) BoundBudget() llm.TokenAccountant {
	if g.inner == nil {
		return nil
	}
	if bh, ok := g.inner.(llm.BudgetHolder); ok {
		return bh.BoundBudget()
	}
	return nil
}

// 编译期回归锚点：审计壳必须满足 BudgetInjector/BudgetHolder——接口漂移或方法
// 改名时在此拦下，不让「预算绑定静默失败」再次溜进发布。
var (
	_ llm.BudgetInjector = egressAuditGen{}
	_ llm.BudgetHolder   = egressAuditGen{}
)

// wrapEgressAudit 给 Generate 链挂掩码审计（nil 安全）。
func wrapEgressAudit(g llm.Generator, log logx.Logger) llm.Generator {
	if g == nil {
		return nil
	}
	return egressAuditGen{inner: g, log: log}
}
