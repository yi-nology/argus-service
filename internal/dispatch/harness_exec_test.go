package dispatch

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/oekit/concurrency/syncx"
	"github.com/oekit/logx"

	"github.com/yi-nology/argus/internal/domain"
	"github.com/yi-nology/argus/internal/harness"
	"github.com/yi-nology/argus/internal/plugin"
)

// fakeHarness 记录生命周期调用并返回预设终态；seq 非空时按调用序返回
// （best-of-N 混合成功/失败分支用）。
type fakeHarness struct {
	mu     sync.Mutex
	starts int
	result harness.Result
	err    error
	seq    []harness.Result
	seqIdx int
	block  chan struct{}
	cancel atomic.Bool
}

func (f *fakeHarness) Describe(context.Context) (harness.Manifest, error) {
	return harness.Manifest{Name: "h"}, nil
}
func (f *fakeHarness) Health(context.Context) (harness.Health, error) {
	return harness.Health{OK: true}, nil
}
func (f *fakeHarness) Start(_ context.Context, req harness.Request) (harness.Handle, error) {
	f.mu.Lock()
	f.starts++
	f.mu.Unlock()
	return harness.Handle{ExecutionID: req.ExecutionID}, nil
}
func (f *fakeHarness) Get(context.Context, string) (harness.State, error) {
	return harness.State{}, nil
}
func (f *fakeHarness) Watch(context.Context, string, string) (<-chan harness.Event, error) {
	ch := make(chan harness.Event)
	close(ch)
	return ch, nil
}
func (f *fakeHarness) Cancel(context.Context, string) (bool, error) {
	f.cancel.Store(true)
	if f.block != nil {
		close(f.block)
	}
	return true, nil
}
func (f *fakeHarness) Result(ctx context.Context, _ string) (harness.Result, error) {
	if f.block != nil {
		select {
		case <-f.block:
		case <-ctx.Done():
			return harness.Result{}, ctx.Err()
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.seq) > 0 {
		i := f.seqIdx
		if i >= len(f.seq) {
			i = len(f.seq) - 1
		}
		f.seqIdx++
		return f.seq[i], nil
	}
	return f.result, f.err
}

func (f *fakeHarness) startCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.starts
}

func harnessReg(t *testing.T, name string, h harness.Harness) *harness.Registry {
	t.Helper()
	hr := harness.NewRegistry()
	if err := hr.Register(name, h); err != nil {
		t.Fatal(err)
	}
	return hr
}

// 已登记 Harness 必须被使用（而不是下沉 AgentPlugin）。
func TestRunViaHarnessUsesRegistry(t *testing.T) {
	d := NewDispatcher(NewRegistry(), logx.Nop())
	r := reg("codex", nil)
	_ = d.reg.Register(r)
	fh := &fakeHarness{result: harness.Result{
		Status:   plugin.StatusCompleted,
		Findings: []domain.Finding{{File: "a.go", Line: 1, Severity: "high", Comment: "x"}},
		Coverage: &plugin.Coverage{FilesTotal: 2, FilesReviewed: 2},
		Usage:    harness.Usage{Reported: true, InputTokens: 11, OutputTokens: 7, ToolCalls: 3},
	}}
	d.WithHarnesses(harnessReg(t, "codex", fh))

	outs := d.RunViaHarness(context.Background(),
		plugin.Task{ID: "t1", AttemptID: "g1"}, []Selection{{Reg: r}}, nil)
	if len(outs) != 1 || outs[0].Err != nil || outs[0].Result == nil {
		t.Fatalf("执行结果缺失：%+v", outs)
	}
	if fh.startCount() != 1 {
		t.Fatalf("Harness Start 应被调用一次，得到 %d", fh.startCount())
	}
	if len(outs[0].Result.Findings) != 1 || outs[0].Result.Coverage == nil {
		t.Fatalf("终态映射失真：%+v", outs[0].Result)
	}
	if outs[0].Usage == nil || !outs[0].Usage.Reported ||
		outs[0].Usage.InputTokens != 11 || outs[0].Usage.ToolCalls != 3 {
		t.Fatalf("Usage 透传失真：%+v", outs[0].Usage)
	}
}

// 未登记 Harness 时惰性套 FromPlugin，delegated 链路不因装配缺失失败。
func TestRunViaHarnessFallsBackToPlugin(t *testing.T) {
	d := NewDispatcher(NewRegistry(), logx.Nop())
	r := reg("acpx", nil)
	_ = d.reg.Register(r)
	outs := d.RunViaHarness(context.Background(), plugin.Task{ID: "t2"}, []Selection{{Reg: r}}, nil)
	if len(outs) != 1 || outs[0].Err != nil || outs[0].Result == nil {
		t.Fatalf("兼容包装执行失败：%+v", outs)
	}
}

// 失败终态映射为 Outcome.Err（熔断/完备性门按状态分流）。
func TestRunViaHarnessFailedStatus(t *testing.T) {
	d := NewDispatcher(NewRegistry(), logx.Nop())
	r := reg("bad", nil)
	_ = d.reg.Register(r)
	d.WithHarnesses(harnessReg(t, "bad", &fakeHarness{result: harness.Result{
		Status: plugin.StatusFailed, Error: "boom",
	}}))
	outs := d.RunViaHarness(context.Background(), plugin.Task{ID: "t3"}, []Selection{{Reg: r}}, nil)
	if len(outs) != 1 || outs[0].Err == nil || outs[0].Result != nil {
		t.Fatalf("failed 终态应落 Err 且不产 Result：%+v", outs[0])
	}
	if !errors.Is(outs[0].Err, context.Canceled) && outs[0].Err.Error() != "boom" {
		t.Fatalf("失败原因失真：%v", outs[0].Err)
	}
}

// 任务级取消：显式 Cancel 后按 skipped 收口，不记执行体失败。
func TestRunViaHarnessCallerCancel(t *testing.T) {
	d := NewDispatcher(NewRegistry(), logx.Nop())
	r := reg("slow", nil)
	_ = d.reg.Register(r)
	block := make(chan struct{})
	fh := &fakeHarness{block: block, result: harness.Result{Status: plugin.StatusCancelled, Error: "canceled"}}
	d.WithHarnesses(harnessReg(t, "slow", fh))

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(10 * time.Millisecond)
		cancel()
	}()
	outs := d.RunViaHarness(ctx, plugin.Task{ID: "t4"}, []Selection{{Reg: r}}, nil)
	if len(outs) != 1 {
		t.Fatalf("outcome 缺失：%+v", outs)
	}
	if !fh.cancel.Load() {
		t.Fatal("调用方取消应触发 Harness.Cancel")
	}
	if outs[0].SkippedReason == "" {
		t.Fatalf("取消应落 skipped，得到 %+v", outs[0])
	}
}

// best-of-N 经 Harness 执行：N 个独立 ExecutionID、聚合结果非空。
func TestRunViaHarnessBestOfN(t *testing.T) {
	d := NewDispatcher(NewRegistry(), logx.Nop())
	r := reg("sampled", nil)
	r.Manifest.ReviewN = 2
	_ = d.reg.Register(r)
	fh := &fakeHarness{result: harness.Result{
		Status:   plugin.StatusCompleted,
		Findings: []domain.Finding{{File: "a.go", Line: 1, Severity: "high", Comment: "x"}},
		Usage:    harness.Usage{Reported: true, InputTokens: 10, OutputTokens: 5},
	}}
	d.WithHarnesses(harnessReg(t, "sampled", fh))
	outs := d.RunViaHarness(context.Background(), plugin.Task{ID: "t5"}, []Selection{{Reg: r}}, nil)
	if len(outs) != 1 || outs[0].Err != nil || outs[0].Result == nil {
		t.Fatalf("采样结果缺失：%+v", outs)
	}
	if fh.startCount() != 2 {
		t.Fatalf("ReviewN=2 应执行两次 Start，得到 %d", fh.startCount())
	}
	if outs[0].Usage == nil || outs[0].Usage.InputTokens != 20 || outs[0].Usage.OutputTokens != 10 {
		t.Fatalf("采样用量应汇总：%+v", outs[0].Usage)
	}
}

// 执行身份：有 AttemptID 时稳定；缺失时每次铸新代次（防重试复用旧终态）。
func TestHarnessExecIDGeneration(t *testing.T) {
	r := reg("x", nil)
	a := harnessExecID(plugin.Task{ID: "t", AttemptID: "g1"}, r, "")
	if b := harnessExecID(plugin.Task{ID: "t", AttemptID: "g1"}, r, ""); a != b {
		t.Fatalf("同代次应稳定：%q vs %q", a, b)
	}
	if c := harnessExecID(plugin.Task{ID: "t", AttemptID: "g2"}, r, ""); c == a {
		t.Fatalf("不同代次应不同：%q", c)
	}
	x := harnessExecID(plugin.Task{ID: "t"}, r, "")
	y := harnessExecID(plugin.Task{ID: "t"}, r, "")
	if x == y {
		t.Fatalf("无 AttemptID 时每次执行应铸新代次：%q", x)
	}
	// 同一任务同一 Bot 的多个工作流步骤必须区分执行身份。
	stepA := harnessExecID(plugin.Task{ID: "t", AttemptID: "g1",
		Artifacts: map[string]string{"workflow_step": "a"}}, r, "")
	stepB := harnessExecID(plugin.Task{ID: "t", AttemptID: "g1",
		Artifacts: map[string]string{"workflow_step": "b"}}, r, "")
	if stepA == stepB {
		t.Fatalf("不同 workflow_step 应产生不同执行身份：%q", stepA)
	}
}

// 终态映射：失败/超时/不支持落 typed error，取消映射 context.Canceled。
func TestHarnessOutcomeStatusMapping(t *testing.T) {
	for _, status := range []plugin.ExecutionStatus{
		plugin.StatusFailed, plugin.StatusTimeout, plugin.StatusUnsupported,
	} {
		_, err := harnessOutcome(harness.Result{Status: status, Error: "boom"})
		if err == nil || plugin.StatusFromError(err) != status {
			t.Fatalf("%s 应映射为 typed error，得到 %v", status, err)
		}
	}
	if _, err := harnessOutcome(harness.Result{Status: plugin.StatusCancelled}); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled 应映射 context.Canceled，得到 %v", err)
	}
	if pr, err := harnessOutcome(harness.Result{
		Status: plugin.StatusPartial,
		Usage:  harness.Usage{Reported: true, InputTokens: 1},
	}); err != nil || pr.Usage == nil {
		t.Fatalf("partial 应保留结果与用量：%+v err=%v", pr, err)
	}
}

// 采样用量只汇总 Reported=true 的样本；全未回报返回 nil（不补零）。
func TestSumSampleUsage(t *testing.T) {
	if got := sumSampleUsage([]plugin.Result{{}, {}}); got != nil {
		t.Fatalf("全未回报应返回 nil：%+v", got)
	}
	got := sumSampleUsage([]plugin.Result{
		{Usage: &plugin.HarnessUsage{Reported: true, InputTokens: 2, OutputTokens: 1}},
		{Usage: &plugin.HarnessUsage{Reported: false, InputTokens: 99}},
	})
	if got == nil || !got.Reported || got.InputTokens != 2 || got.OutputTokens != 1 {
		t.Fatalf("用量汇总失真：%+v", got)
	}
}

// 无可用执行体（登记缺失 + 插件 nil）：单次/采样都 fail-closed。
func TestHarnessRunnerMissingExecutor(t *testing.T) {
	d := NewDispatcher(NewRegistry(), logx.Nop())
	hr := harnessRunner{d: d}
	r := &Registration{Manifest: plugin.AgentManifest{Name: "ghost"}}
	if hr.harnessFor(r) != nil {
		t.Fatal("插件为 nil 时 harnessFor 应返回 nil")
	}
	brk := d.breakerFor(r.Manifest.Name)
	_, gen, err := brk.AllowGen(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	o := &Outcome{}
	hr.runSingle(context.Background(), o, r, plugin.Task{}, time.Second, brk, gen, nil)
	if o.Err == nil {
		t.Fatal("单次执行应 fail-closed")
	}
	_, gen2, err := brk.AllowGen(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	o2 := &Outcome{}
	hr.runSampled(context.Background(), o2, r, plugin.Task{}, 2, time.Second, brk, gen2, nil)
	if o2.Err == nil {
		t.Fatal("采样执行应 fail-closed")
	}
}

// Start 失败 / ctx 为 nil 的防御分支。
type failStartHarness struct{ *fakeHarness }

func (f failStartHarness) Start(context.Context, harness.Request) (harness.Handle, error) {
	return harness.Handle{}, errors.New("start failed")
}

func TestHarnessExecuteStartErrorAndNilCtx(t *testing.T) {
	d := NewDispatcher(NewRegistry(), logx.Nop())
	r := reg("badstart", nil)
	_ = d.reg.Register(r)
	d.WithHarnesses(harnessReg(t, "badstart", &failStartHarness{fakeHarness: &fakeHarness{}}))
	outs := d.RunViaHarness(context.Background(), plugin.Task{ID: "t-start"}, []Selection{{Reg: r}}, nil)
	if len(outs) != 1 || outs[0].Err == nil {
		t.Fatalf("Start 失败应落 Err：%+v", outs)
	}

	hr := harnessRunner{d: d}
	fh := &fakeHarness{result: harness.Result{Status: plugin.StatusCompleted}}
	//lint:ignore SA1012 显式验证 nil ctx 防御分支（生产调用不会传 nil）
	if _, err := hr.execute(nil, fh, "exec-nil", plugin.Task{}, time.Second); err != nil {
		t.Fatalf("nil ctx 不应 panic/失败：%v", err)
	}
}

// 调用方取消在等待执行槽位时按 skipped 收口。
func TestHarnessRunnerGateCanceled(t *testing.T) {
	d := NewDispatcher(NewRegistry(), logx.Nop())
	r := reg("gate-cancel", nil)
	brk := d.breakerFor(r.Manifest.Name)
	_, gen, err := brk.AllowGen(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	// 先占满唯一槽位：否则「槽位空闲+ctx 已取消」双就绪时 select 随机走
	// acquire 分支（CI 实锤的 flake）——占位后 Acquire 只能走 ctx.Done。
	gate := syncx.NewGate(1)
	hold, herr := gate.Acquire(context.Background())
	if herr != nil {
		t.Fatal(herr)
	}
	defer hold()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	o := &Outcome{}
	harnessRunner{d: d}.executeSelection(ctx, o, r, plugin.Task{}, brk, gen, gate, nil)
	if o.SkippedReason == "" {
		t.Fatalf("取消应落 skipped：%+v", o)
	}
}

// best-of-N 混合成功/失败 → partial；全取消 → skipped。
func TestHarnessRunnerSampledPartialAndCanceled(t *testing.T) {
	d := NewDispatcher(NewRegistry(), logx.Nop())
	r := reg("sampled-flaky", nil)
	r.Manifest.ReviewN = 2
	_ = d.reg.Register(r)
	fh := &fakeHarness{seq: []harness.Result{
		{Status: plugin.StatusCompleted, Findings: []domain.Finding{{File: "a.go", Line: 1, Severity: "high", Comment: "x"}}},
		{Status: plugin.StatusFailed, Error: "boom"},
	}}
	block := make(chan struct{})
	ch := &fakeHarness{block: block, result: harness.Result{Status: plugin.StatusCancelled, Error: "canceled"}}
	hrReg := harness.NewRegistry()
	if err := hrReg.Register("sampled-flaky", fh); err != nil {
		t.Fatal(err)
	}
	if err := hrReg.Register("canceled-sampled", ch); err != nil {
		t.Fatal(err)
	}
	d.WithHarnesses(hrReg)
	outs := d.RunViaHarness(context.Background(), plugin.Task{ID: "t-mixed"}, []Selection{{Reg: r}}, nil)
	if len(outs) != 1 || outs[0].Result == nil || outs[0].Err != nil {
		t.Fatalf("部分成功应保留结果：%+v", outs)
	}
	if outs[0].Result.Status != plugin.StatusPartial {
		t.Fatalf("混合采样应聚合为 partial：%+v", outs[0].Result.Status)
	}

	// 全取消：单样本、执行体返回 cancelled，直接走 runSampled 的取消分支。
	cr := reg("canceled-sampled", nil)
	hr := harnessRunner{d: d}
	cbrk := d.breakerFor("canceled-sampled")
	_, cgen, err := cbrk.AllowGen(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	cctx, cancel := context.WithCancel(context.Background())
	cancel()
	o := &Outcome{}
	hr.runSampled(cctx, o, cr, plugin.Task{ID: "t-cancel"}, 1, time.Second, cbrk, cgen, nil)
	if o.SkippedReason == "" {
		t.Fatalf("全取消应落 skipped：%+v", o)
	}
}

// hook 在成功产物落定时触发。
func TestRunViaHarnessHook(t *testing.T) {
	d := NewDispatcher(NewRegistry(), logx.Nop())
	r := reg("hooked", nil)
	_ = d.reg.Register(r)
	d.WithHarnesses(harnessReg(t, "hooked", &fakeHarness{
		result: harness.Result{Status: plugin.StatusCompleted},
	}))
	var called atomic.Int32
	outs := d.RunViaHarnessWithHook(context.Background(), plugin.Task{ID: "t-hook"},
		[]Selection{{Reg: r}}, nil, func(Outcome) { called.Add(1) })
	if len(outs) != 1 || called.Load() != 1 {
		t.Fatalf("hook 应触发一次：outs=%+v called=%d", outs, called.Load())
	}
}
