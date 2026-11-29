// tracewiring_test.go —— S2 三大件接线的行为钉：FanoutEmitter 同步扇出、
// generateOnly 流式开关守恒、RunReAct 的 Session/trace 通路。
//
// 断言纪律：这里全是**同步可见**的行为（FanoutEmitter 在 Publish 内联喂
// collector，投影即时可用）——不需要 waitCond 轮询；需要轮询的是 NewEmbedded
// 的异步 observe 路径（探针 probe_runtime09_test.go 的教训，两相对照正是
// fanout 解法的价值证明）。
package loopadapt

import (
	"context"
	"testing"

	"github.com/cloudwego/eino/components/tool"

	"github.com/yi-nology/goagent-runtime/agentloop"
	"github.com/yi-nology/goagent-runtime/chat"
	"github.com/yi-nology/goagent-runtime/trace"
)

// captureEmitter 记录 Publish 的事件（保序）。
type captureEmitter struct {
	got []string // typ 列表
}

func (c *captureEmitter) Publish(_ context.Context, sessionID, _ string, _ *uint64, typ, _ string, _ map[string]any) error {
	c.got = append(c.got, typ)
	return nil
}

// soloModel 直接实现 chat.Model（runtime 唯一模型面）：记录每次调用是否
// 挂了 OnDelta（流式开关守恒的判据），并按次弹出回复。
type soloModel struct {
	contents  []string
	calls     int
	sawDelta  []bool
	gotDeltas int
}

func (m *soloModel) Chat(_ context.Context, req chat.ChatRequest) (chat.ChatResponse, error) {
	m.calls++
	m.sawDelta = append(m.sawDelta, req.OnDelta != nil)
	if req.OnDelta != nil {
		req.OnDelta(chat.Delta{Kind: chat.DeltaKindText, Text: "x"})
		m.gotDeltas++
	}
	if len(m.contents) == 0 {
		return chat.ChatResponse{Content: "answer"}, nil
	}
	c := m.contents[0]
	if len(m.contents) > 1 {
		m.contents = m.contents[1:]
	}
	return chat.ChatResponse{Content: c}, nil
}

// TestFanoutEmitter_SyncProjection 一级转发 + 二级投影同时可见（同步）。
func TestFanoutEmitter_SyncProjection(t *testing.T) {
	primary := &captureEmitter{}
	collector := trace.NewCollector()
	em := FanoutEmitter(primary, collector)

	if err := em.Publish(context.Background(), "s", "", nil, agentloop.EventRoundStart, "info",
		map[string]any{"run_id": "r1", "round": 1}); err != nil {
		t.Fatalf("Publish: %v", err)
	}
	if len(primary.got) != 1 || primary.got[0] != agentloop.EventRoundStart {
		t.Fatalf("一级事件面未收到: %v", primary.got)
	}
	if collector.RunCount("s") != 1 {
		t.Fatalf("collector 同步可见性破了: RunCount=%d", collector.RunCount("s"))
	}
}

// TestFanoutEmitter_PrimaryErrorSurfaces 一级事件面的错误上抛（agentloop 记
// EmitFailed 用），collector 投影不因此丢失。
func TestFanoutEmitter_PrimaryErrorSurfaces(t *testing.T) {
	collector := trace.NewCollector()
	em := FanoutEmitter(errEmitter{}, collector)
	if err := em.Publish(context.Background(), "s", "", nil, agentloop.EventRoundStart, "info",
		map[string]any{"run_id": "r1"}); err == nil {
		t.Fatal("一级错误应上抛")
	}
	if collector.RunCount("s") != 1 {
		t.Fatal("collector 投影不应受一级错误影响")
	}
}

type errEmitter struct{}

func (errEmitter) Publish(context.Context, string, string, *uint64, string, string, map[string]any) error {
	return context.DeadlineExceeded
}

// TestGenerateOnly_StripsOnDelta 流式开关守恒：generateOnly 包装后模型看到
// 的 OnDelta 恒 nil（走 Generate），旧 DisableStreaming 回滚开关语义不被翻。
func TestGenerateOnly_StripsOnDelta(t *testing.T) {
	inner := &soloModel{contents: []string{"a"}}
	got, err := generateOnly(inner).Chat(context.Background(),
		chat.ChatRequest{OnDelta: func(chat.Delta) {}})
	if err != nil || got.Content != "a" {
		t.Fatalf("got=%v err=%v", got, err)
	}
	if inner.sawDelta[0] {
		t.Fatal("generateOnly 后模型仍看到 OnDelta：非流式开关被翻掉了")
	}
}

// TestRunReActTraceNonStreaming 三大件核心路径：Emitter nil + Trace 非 nil——
// 八问可查、模型仍走 Generate（两全）。
func TestRunReActTraceNonStreaming(t *testing.T) {
	m := &soloModel{contents: []string{"answer"}}
	collector := trace.NewCollector()
	var stats ReActStats
	got, err := RunReAct(context.Background(), ReActSpec{
		SessionPrefix: "tr",
		Model:         func() ChatModel { return m },
		Tools:         func(context.Context) ([]tool.BaseTool, error) { return nil, nil },
		MaxRounds:     3,
		Trace:         collector,
		Label:         "T",
		OnStats:       func(s ReActStats) { stats = s },
	}, "hi")
	if err != nil || got != "answer" {
		t.Fatalf("got=%q err=%v", got, err)
	}
	if m.sawDelta[0] {
		t.Fatal("Emitter nil 的宿主被翻成流式：DeltaSink nil ⇒ Generate 的回滚开关破了")
	}
	if stats.SessionID == "" || stats.RunID == "" {
		t.Fatalf("运行身份缺失: %+v", stats)
	}
	if collector.RunCount(stats.SessionID) != 1 {
		t.Fatalf("RunCount=%d, want 1", collector.RunCount(stats.SessionID))
	}
	if collector.TurnCount(stats.SessionID, stats.RunID) < 1 {
		t.Fatal("TurnCount 应 ≥1（round_start 投影）")
	}
	if _, ok := collector.Session(stats.SessionID); !ok {
		t.Fatal("session 未登记")
	}
}

// TestRunReActTraceWithEmitter 流式形态：一级（capture）与二级（collector）
// 同步同收，模型走流式（OnDelta 挂载）。
func TestRunReActTraceWithEmitter(t *testing.T) {
	m := &soloModel{contents: []string{"answer"}}
	primary := &captureEmitter{}
	collector := trace.NewCollector()
	var stats ReActStats
	got, err := RunReAct(context.Background(), ReActSpec{
		SessionPrefix: "tr2",
		Model:         func() ChatModel { return m },
		Tools:         func(context.Context) ([]tool.BaseTool, error) {
			return []tool.BaseTool{invokableStub{}}, nil
		},
		MaxRounds: 3,
		Emitter:   primary,
		Trace:     collector,
		Label:     "T",
		OnStats:   func(s ReActStats) { stats = s },
	}, "hi")
	if err != nil || got != "answer" {
		t.Fatalf("got=%q err=%v", got, err)
	}
	if !m.sawDelta[0] {
		t.Fatal("Emitter 非 nil 时模型应走流式（OnDelta 挂载）")
	}
	if len(primary.got) == 0 {
		t.Fatal("一级事件面未收到事件")
	}
	if collector.RunCount(stats.SessionID) != 1 {
		t.Fatal("collector 未收到投影")
	}
	if m.gotDeltas == 0 {
		t.Fatal("流式形态模型应产增量（OnDelta 被调用）")
	}
}

// TestRunReActTraceRetryTwoRuns 回喂重试 = 同会话两个 run（RunCount=2），
// 运行身份带回最后一次的 RunID。
func TestRunReActTraceRetryTwoRuns(t *testing.T) {
	m := &soloModel{contents: []string{"", "answer"}} // 首跑空终答 → 重试
	collector := trace.NewCollector()
	var stats ReActStats
	got, err := RunReAct(context.Background(), ReActSpec{
		SessionPrefix: "tr3",
		Model:         func() ChatModel { return m },
		Tools:         func(context.Context) ([]tool.BaseTool, error) { return nil, nil },
		MaxRounds:     3,
		Trace:         collector,
		Label:         "T",
		OnStats:       func(s ReActStats) { stats = s },
	}, "hi")
	if err != nil || got != "answer" {
		t.Fatalf("got=%q err=%v", got, err)
	}
	if stats.Attempts != 2 {
		t.Fatalf("应重试一次: attempts=%d", stats.Attempts)
	}
	if collector.RunCount(stats.SessionID) != 2 {
		t.Fatalf("回喂重试应同会话两 run: RunCount=%d", collector.RunCount(stats.SessionID))
	}
	if collector.TurnCount(stats.SessionID, stats.RunID) < 1 {
		t.Fatal("最后一次 run 的 TurnCount 应 ≥1")
	}
}

// TestFanoutEmitter_EventShape 事件形态与 busEmitter 同构（trace.Handle 依赖
// SessionID/Type/Payload run_id 约定）。
func TestFanoutEmitter_EventShape(t *testing.T) {
	collector := trace.NewCollector()
	em := FanoutEmitter(nil, collector)
	payload := map[string]any{"run_id": "r9", "status": "failed", "error": "boom"}
	if err := em.Publish(context.Background(), "s9", "", nil, agentloop.EventSessionState, "info", payload); err != nil {
		t.Fatalf("Publish: %v", err)
	}
	failures := collector.Failures("s9")
	if len(failures) != 1 || failures[0].RunID != "r9" || failures[0].Error != "boom" {
		t.Fatalf("事件形态不符: %+v", failures)
	}
}
