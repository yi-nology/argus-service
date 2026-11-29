// Package llmnoop 未配置模型（OPENAI_* 空）时的占位 llm.Generator：
// Generate/GenerateJSON 返回明确错误（调用方走既有降级/失败路径），RawModel
// 返回 nil，UsedTokens 返回 0。不许 llm.NewClient(nil, …)——Client.Model 为
// nil，Generate 一调就 nil 指针 panic（栈进 oagentkit 内部不可读；实测
// 任务 t-f9d61adee31b4dc911281341）。无 LLM 部署是合法形态（仅 cli 插件
// 可工作，boot 告警在案）——runner 工作流阶段与 builtin 插件客户端共用本桩。
package llmnoop

import (
	"context"
	"errors"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
	"github.com/oagentkit/llm"
)

// ErrNoLLM 未配置模型的统一错误（调用方日志/降级判据单源）。
var ErrNoLLM = errors.New("LLM 未配置（OPENAI_*），该阶段不可用")

// Generator 占位实现（编译期断言满足 llm.Generator）。
type Generator struct{}

var _ llm.Generator = Generator{}

func (Generator) Generate(context.Context, string, []*schema.Message) (*schema.Message, error) {
	return nil, ErrNoLLM
}

func (Generator) GenerateJSON(context.Context, string, []*schema.Message, any) error {
	return ErrNoLLM
}

func (Generator) UsedTokens() int { return 0 }

func (Generator) RawModel() model.BaseChatModel { return nil }
