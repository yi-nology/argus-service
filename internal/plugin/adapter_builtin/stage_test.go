package adapter_builtin

import (
	"context"
	"testing"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/schema"
	"github.com/oagentkit/llm"
	"github.com/oagentkit/llm/obsx"
	"github.com/yi-nology/argus/internal/plugin"
)

type stageSpyModel struct {
	gotStage string
}

func (m *stageSpyModel) Generate(ctx context.Context, _ []*schema.Message, _ ...model.Option) (*schema.Message, error) {
	m.gotStage = obsx.StageFromContext(ctx)
	return &schema.Message{Role: schema.Assistant, Content: `{"findings":[],"notes":"ok"}`}, nil
}

func (m *stageSpyModel) Stream(ctx context.Context, _ []*schema.Message, _ ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	m.gotStage = obsx.StageFromContext(ctx)
	return nil, nil
}

func (m *stageSpyModel) WithTools(_ []*schema.ToolInfo) (model.ToolCallingChatModel, error) {
	return m, nil
}

type noopTool struct{}

func (noopTool) Info(context.Context) (*schema.ToolInfo, error) {
	return &schema.ToolInfo{Name: "noop", Desc: "noop"}, nil
}

func (noopTool) InvokableRun(context.Context, string, ...tool.Option) (string, error) {
	return "ok", nil
}

func TestInvokeReAct_InjectsPluginStage(t *testing.T) {
	spy := &stageSpyModel{}
	r, err := NewReviewer(
		plugin.AgentManifest{Name: "security"},
		"安全审查",
		llm.NewClient(spy, "fake", nil),
		nil, nil,
		WithReactModel(spy),
		WithToolsHook(func(context.Context, plugin.Task, *llm.Budget) ([]tool.BaseTool, string, error) {
			return []tool.BaseTool{noopTool{}}, "", nil
		}),
	)
	if err != nil {
		t.Fatal(err)
	}
	res, err := r.Invoke(context.Background(), plugin.Task{PR: plugin.PRContext{Title: "t"}})
	if err != nil {
		t.Fatalf("Invoke err: %v", err)
	}
	if len(res.Findings) != 0 {
		t.Fatalf("unexpected findings: %+v", res.Findings)
	}
	if spy.gotStage != "plugin:security" {
		t.Fatalf("ReAct ctx stage=%q want=plugin:security", spy.gotStage)
	}
}
