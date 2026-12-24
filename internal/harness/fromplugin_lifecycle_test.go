package harness

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/oekit/pkg/errors"

	"github.com/yi-nology/argus/internal/plugin"
)

// typedStreamPlugin 按脚本发事件（用于事件类型透传/裁剪测试）。
type typedStreamPlugin struct {
	*fakePlugin
	events []Event
}

func (s *typedStreamPlugin) InvokeStream(ctx context.Context, task plugin.Task,
	onEvent func(Event)) (plugin.Result, error) {
	s.calls.Add(1)
	for _, ev := range s.events {
		onEvent(ev)
	}
	return s.invoke(ctx, task)
}

type probePlugin struct {
	*fakePlugin
	err error
}

func (p probePlugin) Probe(context.Context) error { return p.err }

func completedPlugin() *fakePlugin {
	return &fakePlugin{manifest: plugin.AgentManifest{Name: "req"}, invoke: func(context.Context, plugin.Task) (plugin.Result, error) {
		return plugin.Result{Status: plugin.StatusCompleted}, nil
	}}
}

// 同 ExecutionID 不同请求必须拒绝：不得把旧执行结果冒充成新请求的结果。
func TestStartRejectsDifferentRequestSameID(t *testing.T) {
	h := newHarness(completedPlugin())
	if _, err := h.Start(context.Background(), Request{
		ExecutionID: "dup", Task: plugin.Task{ID: "t1", Kind: "code_review"},
	}); err != nil {
		t.Fatal(err)
	}
	_, err := h.Start(context.Background(), Request{
		ExecutionID: "dup", Task: plugin.Task{ID: "t2", Kind: "code_review"},
	})
	if !errors.Is(err, ErrDuplicate) {
		t.Fatalf("同 ID 不同请求应 ErrDuplicate，得到 %v", err)
	}
	if _, err := h.Result(context.Background(), "dup"); err != nil {
		t.Fatal(err)
	}
}

// 终态执行超过保留期后按 TTL 淘汰，Get 返回 ErrNotFound。
func TestRetentionEvictsFinishedExecution(t *testing.T) {
	now := time.Unix(1000, 0)
	h := FromPlugin(completedPlugin(),
		WithClock(func() time.Time { return now }),
		WithRetention(time.Minute))
	if _, err := h.Start(context.Background(), Request{ExecutionID: "ttl"}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Result(context.Background(), "ttl"); err != nil {
		t.Fatal(err)
	}
	now = now.Add(2 * time.Minute)
	if _, err := h.Get(context.Background(), "ttl"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("超过保留期应 ErrNotFound，得到 %v", err)
	}
}

// 容量满且无可淘汰终态时 fail-closed（不覆盖在途执行）；终态后可被淘汰复用。
func TestCapacityFailClosedThenEvictsFinished(t *testing.T) {
	block := make(chan struct{})
	p := &fakePlugin{manifest: plugin.AgentManifest{Name: "req"}, invoke: func(context.Context, plugin.Task) (plugin.Result, error) {
		<-block
		return plugin.Result{Status: plugin.StatusCompleted}, nil
	}}
	h := FromPlugin(p, WithLimits(1, 8), WithRetention(time.Hour))
	if _, err := h.Start(context.Background(), Request{ExecutionID: "e1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Start(context.Background(), Request{ExecutionID: "e2"}); !errors.Is(err, ErrCapacity) {
		t.Fatalf("容量满应 ErrCapacity，得到 %v", err)
	}
	close(block)
	if _, err := h.Result(context.Background(), "e1"); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Start(context.Background(), Request{ExecutionID: "e2"}); err != nil {
		t.Fatalf("终态执行应可被淘汰腾位，得到 %v", err)
	}
	if _, err := h.Result(context.Background(), "e2"); err != nil {
		t.Fatal(err)
	}
}

// 事件历史上限触发裁剪时，过旧 cursor 订阅先收到 EventTruncated 哨兵。
func TestEventCapEmitsTruncatedSentinel(t *testing.T) {
	sp := &typedStreamPlugin{
		fakePlugin: completedPlugin(),
		events: []Event{
			{Type: EventOutput, Payload: []byte("a")},
			{Type: EventTool, Payload: []byte("b")},
			{Type: EventOutput, Payload: []byte("c")},
		},
	}
	h := FromPlugin(sp, WithLimits(8, 2))
	if _, err := h.Start(context.Background(), Request{ExecutionID: "ev"}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Result(context.Background(), "ev"); err != nil {
		t.Fatal(err)
	}
	got := collect(t, h, "ev", "")
	if len(got) != 3 || got[0].Type != EventTruncated {
		t.Fatalf("应从 truncated 哨兵开始，得到 %+v", got)
	}
	if !strings.Contains(string(got[0].Payload), `"dropped":3`) {
		t.Fatalf("哨兵应携带丢弃条数，得到 %s", got[0].Payload)
	}
	if got[1].Seq != 4 || got[2].Seq != 5 {
		t.Fatalf("裁剪后序号应保持单调，得到 %+v", got)
	}
	if fresh := collect(t, h, "ev", "3"); len(fresh) != 2 || fresh[0].Type == EventTruncated {
		t.Fatalf("cursor=3 在保留区间内不应有哨兵，得到 %+v", fresh)
	}
}

// 调用方 ctx 取消不应终止已受理执行（与连接生命周期解耦）。
func TestExecutionDecoupledFromCallerContext(t *testing.T) {
	release := make(chan struct{})
	p := &fakePlugin{manifest: plugin.AgentManifest{Name: "req"}, invoke: func(ctx context.Context, _ plugin.Task) (plugin.Result, error) {
		select {
		case <-release:
			return plugin.Result{Status: plugin.StatusCompleted}, nil
		case <-ctx.Done():
			return plugin.Result{}, ctx.Err()
		}
	}}
	h := newHarness(p)
	parent, cancel := context.WithCancel(context.Background())
	if _, err := h.Start(parent, Request{ExecutionID: "detached"}); err != nil {
		t.Fatal(err)
	}
	cancel()
	close(release)
	res, err := h.Result(context.Background(), "detached")
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != plugin.StatusCompleted {
		t.Fatalf("调用方取消不应杀死执行，得到 %+v", res)
	}
}

// 插件不响应 ctx 时 Cancel 仍在宽限期后强制落终态。
func TestCancelForcesTerminalWhenPluginIgnoresContext(t *testing.T) {
	block := make(chan struct{})
	p := &fakePlugin{manifest: plugin.AgentManifest{Name: "req"}, invoke: func(context.Context, plugin.Task) (plugin.Result, error) {
		<-block
		return plugin.Result{Status: plugin.StatusCompleted}, nil
	}}
	h := FromPlugin(p, WithCancelDeadline(20*time.Millisecond))
	if _, err := h.Start(context.Background(), Request{ExecutionID: "stuck-cancel"}); err != nil {
		t.Fatal(err)
	}
	if ok, err := h.Cancel(context.Background(), "stuck-cancel"); err != nil || !ok {
		t.Fatalf("Cancel 应受理：ok=%v err=%v", ok, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	res, err := h.Result(ctx, "stuck-cancel")
	if err != nil {
		t.Fatalf("强制收口应返回终态而非阻塞：%v", err)
	}
	if res.Status != plugin.StatusCancelled || res.Error == "" {
		t.Fatalf("应落 cancelled 终态，得到 %+v", res)
	}
	close(block)
}

// 插件不响应 ctx 时超时仍在宽限期后强制落 timeout 终态。
func TestTimeoutForcesTerminalWhenPluginIgnoresContext(t *testing.T) {
	block := make(chan struct{})
	p := &fakePlugin{manifest: plugin.AgentManifest{Name: "req"}, invoke: func(context.Context, plugin.Task) (plugin.Result, error) {
		<-block
		return plugin.Result{Status: plugin.StatusCompleted}, nil
	}}
	h := FromPlugin(p, WithTimeoutGrace(20*time.Millisecond))
	if _, err := h.Start(context.Background(), Request{ExecutionID: "stuck-timeout", Timeout: 20 * time.Millisecond}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	res, err := h.Result(ctx, "stuck-timeout")
	if err != nil {
		t.Fatalf("超时强制收口应返回终态：%v", err)
	}
	if res.Status != plugin.StatusTimeout {
		t.Fatalf("应落 timeout 终态，得到 %+v", res)
	}
	close(block)
}

// Usage 与事件类型透传。
func TestUsageAndEventTypeMapped(t *testing.T) {
	sp := &typedStreamPlugin{
		fakePlugin: &fakePlugin{manifest: plugin.AgentManifest{Name: "req"}, invoke: func(context.Context, plugin.Task) (plugin.Result, error) {
			return plugin.Result{
				Status: plugin.StatusCompleted,
				Usage: &plugin.HarnessUsage{
					Reported: true, InputTokens: 11, OutputTokens: 7, ToolCalls: 3,
				},
			}, nil
		}},
		events: []Event{{Type: EventTool, Payload: []byte("tool")}},
	}
	h := newHarness(sp)
	if _, err := h.Start(context.Background(), Request{ExecutionID: "usage"}); err != nil {
		t.Fatal(err)
	}
	res, err := h.Result(context.Background(), "usage")
	if err != nil {
		t.Fatal(err)
	}
	if !res.Usage.Reported || res.Usage.InputTokens != 11 || res.Usage.OutputTokens != 7 || res.Usage.ToolCalls != 3 {
		t.Fatalf("Usage 映射失真：%+v", res.Usage)
	}
	var sawTool bool
	for _, ev := range collect(t, h, "usage", "") {
		if ev.Type == EventTool {
			sawTool = true
		}
	}
	if !sawTool {
		t.Fatal("StreamingPlugin 的 tool 事件类型应透传")
	}
}

// 实现 PluginProbe 的插件由 Health 做真实探测。
func TestHealthUsesProbe(t *testing.T) {
	base := completedPlugin()
	h := newHarness(probePlugin{fakePlugin: base, err: errors.New("binary missing")})
	health, err := h.Health(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if health.OK || !strings.Contains(health.Message, "binary missing") {
		t.Fatalf("探测失败应报 OK=false：%+v", health)
	}
	ok := newHarness(probePlugin{fakePlugin: base})
	if health, _ := ok.Health(context.Background()); !health.OK {
		t.Fatalf("探测通过应 OK=true：%+v", health)
	}
}

// TestCancelConcurrentWithFinishNoPanicOrRace 并发取消与自然完成竞态（#320）：
// Cancel 锁外直读 ex.cancel 与 finish 锁内置 nil 交错会构成数据竞争并在交错
// 窗口发起 nil 调用 panic；-race 下反复对撞钉住修复。
func TestCancelConcurrentWithFinishNoPanicOrRace(t *testing.T) {
	for i := 0; i < 300; i++ {
		release := make(chan struct{})
		p := &fakePlugin{manifest: plugin.AgentManifest{Name: "req"}, invoke: func(context.Context, plugin.Task) (plugin.Result, error) {
			<-release
			return plugin.Result{Status: plugin.StatusCompleted}, nil
		}}
		h := FromPlugin(p, WithCancelDeadline(50*time.Millisecond))
		id := fmt.Sprintf("race-%d", i)
		if _, err := h.Start(context.Background(), Request{ExecutionID: id}); err != nil {
			t.Fatal(err)
		}
		start := make(chan struct{})
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			_, _ = h.Cancel(context.Background(), id)
		}()
		go func() {
			defer wg.Done()
			<-start
			close(release)
		}()
		close(start)
		wg.Wait()
		if _, err := h.Result(context.Background(), id); err != nil {
			t.Fatalf("执行 %s 未落终态: %v", id, err)
		}
	}
}
