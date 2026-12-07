package harness

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/oekit/pkg/errors"

	"github.com/yi-nology/argus/internal/domain"
	"github.com/yi-nology/argus/internal/plugin"
)

type fakePlugin struct {
	manifest plugin.AgentManifest
	invoke   func(ctx context.Context, task plugin.Task) (plugin.Result, error)
	calls    atomic.Int32
}

func (f *fakePlugin) Manifest() plugin.AgentManifest { return f.manifest }

func (f *fakePlugin) Invoke(ctx context.Context, task plugin.Task) (plugin.Result, error) {
	f.calls.Add(1)
	return f.invoke(ctx, task)
}

type streamingPlugin struct {
	*fakePlugin
	onOutput []byte
}

func (s *streamingPlugin) InvokeStream(ctx context.Context, task plugin.Task,
	onEvent func(Event)) (plugin.Result, error) {
	s.calls.Add(1)
	onEvent(Event{Type: EventOutput, Payload: s.onOutput})
	return s.invoke(ctx, task)
}

type resumerPlugin struct{ *fakePlugin }

func (resumerPlugin) SupportsSessionResume() bool { return true }

func newHarness(p plugin.AgentPlugin) *PluginHarness { return FromPlugin(p) }

func TestDescribeCapabilities(t *testing.T) {
	base := &fakePlugin{manifest: plugin.AgentManifest{
		Name: "codex", Version: "1.2.3", Kind: plugin.KindRemote,
		Protocol: plugin.ProtocolMCP, Skills: []string{"s1"},
	}, invoke: func(context.Context, plugin.Task) (plugin.Result, error) { return plugin.Result{}, nil }}

	m, err := newHarness(base).Describe(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if m.Name != "codex" || m.Version != "1.2.3" || m.Kind != "remote" {
		t.Fatalf("manifest 映射失真：%+v", m)
	}
	c := m.Capabilities
	if !c.StructuredOutput || !c.Cancellation || !c.ArtifactOutput {
		t.Fatalf("默认能力缺失：%+v", c)
	}
	if c.Streaming || c.SessionResume || c.UsageReporting {
		t.Fatalf("未实现的能力不得声明：%+v", c)
	}
	if !c.MCP || !c.Skills {
		t.Fatalf("MCP/Skills 应声明：%+v", c)
	}

	sp := &streamingPlugin{fakePlugin: base}
	if got, _ := newHarness(sp).Describe(context.Background()); !got.Capabilities.Streaming {
		t.Fatal("StreamingPlugin 应声明 Streaming=true")
	}
	rp := &resumerPlugin{fakePlugin: base}
	if got, _ := newHarness(rp).Describe(context.Background()); !got.Capabilities.SessionResume {
		t.Fatal("SessionResumer=true 应声明 SessionResume=true")
	}
}

func TestStartIdempotentAndResult(t *testing.T) {
	p := &fakePlugin{manifest: plugin.AgentManifest{Name: "req"}, invoke: func(context.Context, plugin.Task) (plugin.Result, error) {
		return plugin.Result{
			Status:   plugin.StatusCompleted,
			Findings: []domain.Finding{{File: "a.go", Line: 1, Severity: "high", Comment: "x"}},
			Coverage: &plugin.Coverage{FilesTotal: 2, FilesReviewed: 2},
			Artifact: map[string]string{"k": "v"},
			Notes:    "done",
		}, nil
	}}
	h := newHarness(p)
	h1, err := h.Start(context.Background(), Request{ExecutionID: "exec-1", AttemptID: "1", Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	h2, err := h.Start(context.Background(), Request{ExecutionID: "exec-1"})
	if err != nil {
		t.Fatal(err)
	}
	if h1 != h2 {
		t.Fatalf("同 ExecutionID 应返回同一 Handle：%+v vs %+v", h1, h2)
	}
	res, err := h.Result(context.Background(), "exec-1")
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != plugin.StatusCompleted || len(res.Findings) != 1 || res.Coverage == nil || res.Artifacts["k"] != "v" {
		t.Fatalf("结果映射失真：%+v", res)
	}
	if p.calls.Load() != 1 {
		t.Fatalf("幂等 Start 不应重复执行，calls=%d", p.calls.Load())
	}
	st, err := h.Get(context.Background(), "exec-1")
	if err != nil || st.Status != plugin.StatusCompleted || st.EndedAt.IsZero() {
		t.Fatalf("Get 终态失真：%+v err=%v", st, err)
	}

	events := collect(t, h, "exec-1", "")
	if len(events) != 2 || events[0].Type != EventStarted || events[1].Type != EventFinished {
		t.Fatalf("事件应按 started→finished 顺序，得到 %+v", events)
	}
}

func TestCancelWins(t *testing.T) {
	block := make(chan struct{})
	p := &fakePlugin{manifest: plugin.AgentManifest{Name: "req"}, invoke: func(ctx context.Context, _ plugin.Task) (plugin.Result, error) {
		select {
		case <-block:
			return plugin.Result{Status: plugin.StatusCompleted}, nil
		case <-ctx.Done():
			return plugin.Result{}, ctx.Err()
		}
	}}
	h := newHarness(p)
	if _, err := h.Start(context.Background(), Request{ExecutionID: "exec-cancel"}); err != nil {
		t.Fatal(err)
	}
	ok, err := h.Cancel(context.Background(), "exec-cancel")
	if err != nil || !ok {
		t.Fatalf("Cancel 应成功：ok=%v err=%v", ok, err)
	}
	res, err := h.Result(context.Background(), "exec-cancel")
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != plugin.StatusCancelled || res.Error == "" {
		t.Fatalf("取消先到应落 cancelled：%+v", res)
	}
	if ok, _ := h.Cancel(context.Background(), "exec-cancel"); ok {
		t.Fatal("终态后 Cancel 应返回 false")
	}
	close(block)
}

func TestErrorMapsToStatus(t *testing.T) {
	p := &fakePlugin{manifest: plugin.AgentManifest{Name: "req"}, invoke: func(context.Context, plugin.Task) (plugin.Result, error) {
		return plugin.Result{}, plugin.NewExecutionError(plugin.StatusTimeout, errors.New("slow"))
	}}
	h := newHarness(p)
	if _, err := h.Start(context.Background(), Request{ExecutionID: "exec-timeout"}); err != nil {
		t.Fatal(err)
	}
	res, err := h.Result(context.Background(), "exec-timeout")
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != plugin.StatusTimeout || !strings.Contains(res.Error, "slow") {
		t.Fatalf("typed 错误状态映射失真：%+v", res)
	}
}

func TestPartialEmitsFinished(t *testing.T) {
	p := &fakePlugin{manifest: plugin.AgentManifest{Name: "req"}, invoke: func(context.Context, plugin.Task) (plugin.Result, error) {
		return plugin.Result{Status: plugin.StatusPartial}, nil
	}}
	h := newHarness(p)
	if _, err := h.Start(context.Background(), Request{ExecutionID: "exec-partial"}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Result(context.Background(), "exec-partial"); err != nil {
		t.Fatal(err)
	}
	events := collect(t, h, "exec-partial", "")
	if events[len(events)-1].Type != EventFinished {
		t.Fatalf("partial 是成功收口（incomplete 但非失败），终事件应为 finished：%+v", events)
	}
}

func TestWatchCursor(t *testing.T) {
	p := &fakePlugin{manifest: plugin.AgentManifest{Name: "req"}, invoke: func(context.Context, plugin.Task) (plugin.Result, error) {
		return plugin.Result{Status: plugin.StatusCompleted}, nil
	}}
	h := newHarness(p)
	if _, err := h.Start(context.Background(), Request{ExecutionID: "exec-watch"}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Result(context.Background(), "exec-watch"); err != nil {
		t.Fatal(err)
	}
	if got := collect(t, h, "exec-watch", "1"); len(got) != 1 || got[0].Seq != 2 {
		t.Fatalf("cursor=1 应只重放 seq2，得到 %+v", got)
	}
	if got := collect(t, h, "exec-watch", "99"); len(got) != 0 {
		t.Fatalf("cursor 超过末尾应无事件，得到 %+v", got)
	}
	if got := collect(t, h, "exec-watch", "bad"); len(got) != 2 {
		t.Fatalf("非法 cursor 应从头发，得到 %+v", got)
	}
}

func TestSessionResumeGuard(t *testing.T) {
	plain := &fakePlugin{manifest: plugin.AgentManifest{Name: "req"}, invoke: func(context.Context, plugin.Task) (plugin.Result, error) {
		return plugin.Result{}, nil
	}}
	if _, err := newHarness(plain).Start(context.Background(),
		Request{ExecutionID: "e1", SessionID: "s1"}); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("不支持续跑时非空 SessionID 应拒绝，得到 %v", err)
	}

	var gotSession string
	resumer := &resumerPlugin{fakePlugin: &fakePlugin{
		manifest: plugin.AgentManifest{Name: "req"},
		invoke: func(_ context.Context, task plugin.Task) (plugin.Result, error) {
			gotSession = task.SessionID
			return plugin.Result{Status: plugin.StatusCompleted}, nil
		},
	}}
	h := newHarness(resumer)
	if _, err := h.Start(context.Background(), Request{ExecutionID: "e2", SessionID: "s2"}); err != nil {
		t.Fatalf("支持续跑时 SessionID 应透传：%v", err)
	}
	if _, err := h.Result(context.Background(), "e2"); err != nil {
		t.Fatal(err)
	}
	if gotSession != "s2" {
		t.Fatalf("Task.SessionID 未透传：%q", gotSession)
	}
}

func TestResultWaitRespectsContext(t *testing.T) {
	block := make(chan struct{})
	p := &fakePlugin{manifest: plugin.AgentManifest{Name: "req"}, invoke: func(ctx context.Context, _ plugin.Task) (plugin.Result, error) {
		select {
		case <-block:
			return plugin.Result{Status: plugin.StatusCompleted}, nil
		case <-ctx.Done():
			return plugin.Result{}, ctx.Err()
		}
	}}
	h := newHarness(p)
	if _, err := h.Start(context.Background(), Request{ExecutionID: "exec-wait"}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := h.Result(ctx, "exec-wait"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("非终态 Result 应随 ctx 结束，得到 %v", err)
	}
	if ok, _ := h.Cancel(context.Background(), "exec-wait"); !ok {
		t.Fatal("清理取消失败")
	}
	if _, err := h.Result(context.Background(), "exec-wait"); err != nil {
		t.Fatal(err)
	}
	close(block)
}

func TestPanicBecomesFailed(t *testing.T) {
	p := &fakePlugin{manifest: plugin.AgentManifest{Name: "req"}, invoke: func(context.Context, plugin.Task) (plugin.Result, error) {
		panic("boom")
	}}
	h := newHarness(p)
	if _, err := h.Start(context.Background(), Request{ExecutionID: "exec-panic"}); err != nil {
		t.Fatal(err)
	}
	res, err := h.Result(context.Background(), "exec-panic")
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != plugin.StatusFailed || !strings.Contains(res.Error, "panic") {
		t.Fatalf("panic 应收敛为 failed：%+v", res)
	}
}

func TestStreamingEvents(t *testing.T) {
	sp := &streamingPlugin{
		fakePlugin: &fakePlugin{manifest: plugin.AgentManifest{Name: "req"}, invoke: func(context.Context, plugin.Task) (plugin.Result, error) {
			return plugin.Result{Status: plugin.StatusCompleted}, nil
		}},
		onOutput: []byte("chunk"),
	}
	h := newHarness(sp)
	if _, err := h.Start(context.Background(), Request{ExecutionID: "exec-stream"}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Result(context.Background(), "exec-stream"); err != nil {
		t.Fatal(err)
	}
	events := collect(t, h, "exec-stream", "")
	var sawOutput bool
	for _, ev := range events {
		if ev.Type == EventOutput && string(ev.Payload) == "chunk" {
			sawOutput = true
		}
	}
	if !sawOutput {
		t.Fatalf("流式 output 事件缺失：%+v", events)
	}
}

func TestNotFound(t *testing.T) {
	h := newHarness(&noopPlugin{})
	if _, err := h.Get(context.Background(), "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Get 应返回 ErrNotFound，得到 %v", err)
	}
	if _, err := h.Watch(context.Background(), "missing", ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Watch 应返回 ErrNotFound，得到 %v", err)
	}
	if _, err := h.Result(context.Background(), "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Result 应返回 ErrNotFound，得到 %v", err)
	}
	if _, err := h.Cancel(context.Background(), "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Cancel 应返回 ErrNotFound，得到 %v", err)
	}
}

func collect(t *testing.T, h *PluginHarness, id, cursor string) []Event {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	ch, err := h.Watch(ctx, id, cursor)
	if err != nil {
		t.Fatalf("Watch: %v", err)
	}
	var out []Event
	for ev := range ch {
		out = append(out, ev)
	}
	return out
}
