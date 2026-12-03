package runner

import (
	"context"
	"testing"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
	"github.com/oagentkit/llm"
	"github.com/yi-nology/argus/internal/config"
)

type taggedChatModel struct{ tag string }

func (m *taggedChatModel) Generate(context.Context, []*schema.Message, ...model.Option) (*schema.Message, error) {
	return &schema.Message{Role: schema.Assistant, Content: m.tag}, nil
}

func (m *taggedChatModel) Stream(context.Context, []*schema.Message, ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	return nil, nil
}

// TestBuildWorkflow_R3PrefersWrappedModelOverRawModel 钉住 43 实弹根因：
// 生产装配同时注入 LLM 与包装好的 Model（models.React，含 Rate+Fit+Continue+Retry）时，
// 未配 ARGUS_MODEL_R3（R3Model==nil）的 R3 必须优先走 Model，不得回退到裸 LLM.RawModel()。
func TestBuildWorkflow_R3PrefersWrappedModelOverRawModel(t *testing.T) {
	raw := &taggedChatModel{tag: "raw"}
	wrapped := &taggedChatModel{tag: "wrapped-react"}
	r := &Runner{
		Cfg:   &config.Config{},
		LLM:   llm.NewClient(raw, "m", nil),
		Model: wrapped,
	}
	wf := buildWorkflow(r, context.Background(), nil)
	if wf.R3ChatModel != wrapped {
		t.Fatalf("R3ChatModel 应优先使用已包装的 b.Model，实得 %#v", wf.R3ChatModel)
	}

	// 仅配 LLM（无 Model）时仍回落 RawModel（兼容单测直构）
	rRaw := &Runner{
		Cfg: &config.Config{},
		LLM: llm.NewClient(raw, "m", nil),
	}
	wfRaw := buildWorkflow(rRaw, context.Background(), nil)
	if wfRaw.R3ChatModel != raw {
		t.Fatalf("无 b.Model 时应回落 RawModel，实得 %#v", wfRaw.R3ChatModel)
	}
}
