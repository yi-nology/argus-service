package adapter_builtin

import (
	"context"
	"sync"
	"testing"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/schema"
	"github.com/oagentkit/llm"
	"github.com/oekit/logx"
	"github.com/yi-nology/argus/internal/plugin"
)

// scriptedModel 按次弹出回复的顺序模型（末条粘住）：先要工具、再终答的两段脚本。
type scriptedModel struct {
	mu  sync.Mutex
	seq []*schema.Message
}

func (m *scriptedModel) next() *schema.Message {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.seq) == 0 {
		return &schema.Message{Role: schema.Assistant, Content: "{}"}
	}
	msg := m.seq[0]
	if len(m.seq) > 1 {
		m.seq = m.seq[1:]
	}
	return msg
}

func (m *scriptedModel) Generate(context.Context, []*schema.Message, ...model.Option) (*schema.Message, error) {
	return m.next(), nil
}

func (m *scriptedModel) Stream(context.Context, []*schema.Message, ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	return schema.StreamReaderFromArray([]*schema.Message{m.next()}), nil
}

// TestInvokeReAct_TraceSlowestTool S2 trace 八问消费面：真实工具调用后
// OnStats 的最慢工具留痕分支可达（collector 经 FanoutEmitter 同步可见）。
func TestInvokeReAct_TraceSlowestTool(t *testing.T) {
	const findingsJSON = `{"findings":[{"file":"a.go","comment":"c"}],"notes":""}`
	m := &scriptedModel{seq: []*schema.Message{
		{Role: schema.Assistant, ToolCalls: []schema.ToolCall{{
			ID: "c1", Type: "function",
			Function: schema.FunctionCall{Name: "noop", Arguments: "{}"},
		}}},
		{Role: schema.Assistant, Content: findingsJSON},
	}}
	r, err := NewReviewer(plugin.AgentManifest{Name: "req"}, "sec", &fakeGen{}, nil, nil,
		WithToolsHook(func(context.Context, plugin.Task, *llm.Budget) ([]tool.BaseTool, string, error) {
			return []tool.BaseTool{&fakeInvokableTool{name: "noop"}}, "策略", nil
		}),
		WithReactModel(m), WithLogger(logx.Nop()))
	if err != nil {
		t.Fatal(err)
	}
	res, err := r.Invoke(context.Background(), plugin.Task{})
	if err != nil {
		t.Fatalf("Invoke: %v", err)
	}
	if len(res.Findings) != 1 {
		t.Fatalf("findings 解析失真: %+v", res)
	}
}
