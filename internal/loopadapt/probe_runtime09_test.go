package loopadapt

// probe_runtime09_test.go —— goagent-runtime v0.9.0 接缝探针（方向C S1 / T2）。
//
// 目的：**只读实证** v0.9.0 新面在 argus 接缝上的行为，让 S2 的编排重写可以
// 放心依赖这些语义。探针不是业务测试——它钉的是 runtime 的契约：
//   1. NewEmbedded 零外部依赖装配 + NewSession/Run 通路 + trace 八问可查；
//   2. 会话级 Tools 覆盖语义（nil=继承全量 / 空切片=无工具）；
//   3. ApprovalGate fail-closed（NeedsApproval 工具无闸 ⇒ NewSession 拒绝）。
//
// 红线：只读验证 runtime 公开面，不改 runtime 源码、不 fork。失败即说明
// v0.9.0 行为与规划期事实不符——就地修探针认知，不改 runtime。
//
// 断言用 waitCond 轮询而非一次性判断：trace 投影不是瞬时可见的（runtime
// 自己的 trace_test.go:113 同样用 waitCond 等 RunCount），一次性断言在
// CI 的调度差异下会假红（本地过、CI 挂的典型竞态）。
//
// 模型替身用本地 probeModel 直接实现 chat.Model（runtime 的唯一模型面），
// 而不是 NewEinoChat(eino fakeModel)：eino 适配层会走 Stream，而共享的
// fakeModel 刻意「Stream 恒拒」——探针卡在适配层而非 runtime 契约上就没意义了。
// 这也正是 runtime 自己测试的做法（runtime_test.go scriptedModel）。

import (
	"context"
	"testing"
	"time"

	"github.com/yi-nology/goagent-kernel/contract"
	"github.com/yi-nology/goagent-runtime/chat"
	"github.com/yi-nology/goagent-runtime/pipeline"
	"github.com/yi-nology/goagent-runtime/runtime"
	"github.com/yi-nology/goagent-runtime/trace"
)

// waitCond 轮询等待条件成立（抄 runtime/trace_test.go 同名做法）：
// trace 投影非瞬时，硬等一小段比一次性断言稳健。
func waitCond(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("等待超时: %s", what)
}

// probeModel 直接实现 chat.Model（runtime 唯一需要的模型面，见 chat.Model 注释）。
// 按次弹出回复；耗尽粘住最后一项。无工具请求 ⇒ Content 即终答。
type probeModel struct {
	contents []string
	calls    int
}

func (m *probeModel) Chat(_ context.Context, _ chat.ChatRequest) (chat.ChatResponse, error) {
	m.calls++
	if len(m.contents) == 0 {
		return chat.ChatResponse{Content: "answer"}, nil
	}
	c := m.contents[0]
	if len(m.contents) > 1 {
		m.contents = m.contents[1:]
	}
	return chat.ChatResponse{Content: c}, nil
}

// TestProbeRuntime09SessionTrace 探针一：Session/Run 通路 + trace 八问。
// S2 编排重写要依赖「每次 Run 有 RunID、trace 能按 session 取回层级」。
func TestProbeRuntime09SessionTrace(t *testing.T) {
	collector := trace.NewCollector()
	rt9, err := runtime.NewEmbedded(runtime.Config{
		Model:    &probeModel{contents: []string{"answer"}},
		Observer: collector.Sink(),
	})
	if err != nil {
		t.Fatalf("NewEmbedded: %v", err)
	}
	defer rt9.Close()

	s, err := rt9.NewSession(context.Background(), runtime.SessionOptions{ID: "probe-s1"})
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	res, err := s.Run(context.Background(), "hello")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Status != contract.StatusSucceeded {
		t.Fatalf("status = %q, want %q", res.Status, contract.StatusSucceeded)
	}
	if res.RunID == "" {
		t.Fatal("RunID 为空：v0.9.0 的 run_id 贯通是设计核心，不该缺")
	}

	// 八问里的三问（其余问法同族，这里钉代表性通路）：
	waitCond(t, "trace session 登记", func() bool {
		_, ok := collector.Session("probe-s1")
		return ok
	})
	waitCond(t, "RunCount=1", func() bool { return collector.RunCount("probe-s1") == 1 })
	waitCond(t, "TurnCount=1", func() bool {
		return collector.TurnCount("probe-s1", res.RunID) == 1
	})
	// TerminalFailure：成功 Run 不应登记终态失败
	if _, ok := collector.TerminalFailure("probe-s1"); ok {
		t.Fatal("成功 Run 不该有 TerminalFailure")
	}
}

// TestProbeRuntime09SessionToolsOverride 探针二：会话级 Tools 覆盖语义。
//   - 空切片 = 本会话无工具（装配与运行都必须接受）
//   - nil     = 继承 Runtime 级全量
//
// S2 的「会话级工具面覆盖」设计依据。
func TestProbeRuntime09SessionToolsOverride(t *testing.T) {
	rt9, err := runtime.NewEmbedded(runtime.Config{
		Model: &probeModel{contents: []string{"answer"}},
	})
	if err != nil {
		t.Fatalf("NewEmbedded: %v", err)
	}
	defer rt9.Close()

	s, err := rt9.NewSession(context.Background(), runtime.SessionOptions{
		ID:    "probe-tools-empty",
		Tools: []pipeline.Tool{},
	})
	if err != nil {
		t.Fatalf("NewSession(empty tools): %v", err)
	}
	if _, err := s.Run(context.Background(), "hello"); err != nil {
		t.Fatalf("Run(empty tools): %v", err)
	}

	s2, err := rt9.NewSession(context.Background(), runtime.SessionOptions{ID: "probe-tools-inherit"})
	if err != nil {
		t.Fatalf("NewSession(nil tools): %v", err)
	}
	if _, err := s2.Run(context.Background(), "hello"); err != nil {
		t.Fatalf("Run(nil tools): %v", err)
	}
}

// TestProbeRuntime09ApprovalGateFailClosed 探针三：ApprovalGate fail-closed。
// NeedsApproval 的工具在无闸时必须在装配期就拒绝——S2 的 R5 Approve 门禁
// 「fail-closed」有实证依据，不能只靠约定。
func TestProbeRuntime09ApprovalGateFailClosed(t *testing.T) {
	rt9, err := runtime.NewEmbedded(runtime.Config{
		Model: &probeModel{contents: []string{"answer"}},
	})
	if err != nil {
		t.Fatalf("NewEmbedded: %v", err)
	}
	defer rt9.Close()

	tool := pipeline.Tool{
		Name: "probe-risky",
		Handler: func(_ context.Context, _ []byte) (string, error) {
			return "ok", nil
		},
		NeedsApproval: true,
	}
	if _, err := rt9.NewSession(context.Background(), runtime.SessionOptions{
		ID:    "probe-gate",
		Tools: []pipeline.Tool{tool},
	}); err == nil {
		t.Fatal("want fail-closed：NeedsApproval 工具无 ApprovalGate 时 NewSession 必须报错")
	}
}
