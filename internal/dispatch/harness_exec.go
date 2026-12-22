// harness_exec.go —— V13.1：Harness 生命周期执行面。
//
// 与 Run（AgentPlugin.Invoke）共享同一套预算/熔断/并发/超时治理（runSelections），
// 差异只在单插件执行体：Harness 走 Start → Result，执行身份是 ExecutionID +
// 请求摘要；调用方连接取消由显式 Cancel 收口，执行本身与连接生命周期解耦。
//
// 执行策略收在 harnessRunner（Dispatcher 上的方法数受 archcheck 阈值约束，
// 新增机制放独立类型，只留两个入口方法）。
package dispatch

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/oagentkit/llm"
	"github.com/oekit/concurrency/async"
	"github.com/oekit/concurrency/breaker"
	"github.com/oekit/concurrency/syncx"

	"github.com/yi-nology/argus/internal/harness"
	"github.com/yi-nology/argus/internal/plugin"
)

// harnessExecSeq 无 AttemptID 时的本地代次（直接测试/嵌入式调用）。生产
// runner 恒注入 per-execute nonce；这里只保证同一进程内不跨执行复用终态。
var harnessExecSeq atomic.Uint64

// RunViaHarness 通过 Harness 生命周期执行选中插件（delegated/外部执行体）。
// 预算、熔断、并发闸门、best-of-N 与 Run 同语义。
func (d *Dispatcher) RunViaHarness(ctx context.Context, task plugin.Task, sel []Selection, budget *llm.Budget) []Outcome {
	return d.RunViaHarnessWithHook(ctx, task, sel, budget, nil)
}

// RunViaHarnessWithHook 同 RunViaHarness，成功产物落定时同步触发 hook。
func (d *Dispatcher) RunViaHarnessWithHook(ctx context.Context, task plugin.Task, sel []Selection,
	budget *llm.Budget, hook OutcomeHook) []Outcome {
	hr := harnessRunner{d: d}
	return d.runSelections(ctx, task, sel, budget, hook, hr.executeSelection)
}

// harnessRunner Harness 执行策略（与 Dispatcher 分开承载，避免主类型方法膨胀）。
type harnessRunner struct {
	d *Dispatcher
}

// harnessFor 取插件对应的 Harness：优先登记簿，未登记时惰性套 FromPlugin
// 兼容包装（不因装配缺失让 delegated 链路直接失败）。
func (h harnessRunner) harnessFor(reg *Registration) harness.Harness {
	name := reg.Manifest.Name
	if h.d.harnesses != nil {
		if hr, ok := h.d.harnesses.Get(name); ok && hr != nil {
			return hr
		}
	}
	if v, ok := h.d.lazyHarness.Load(name); ok {
		return v.(harness.Harness)
	}
	hr := harness.FromPlugin(reg.Plugin)
	if hr == nil {
		return nil
	}
	actual, _ := h.d.lazyHarness.LoadOrStore(name, hr)
	return actual.(harness.Harness)
}

// executeSelection 与 native 执行体同构：并发名额 → 超时 → best-of-N 或单次。
func (h harnessRunner) executeSelection(ctx context.Context, o *Outcome, reg *Registration,
	task plugin.Task, brk breaker.GenBreaker, gen uint64, gate *syncx.Gate, hook OutcomeHook) {
	release, gerr := gate.Acquire(ctx)
	if gerr != nil {
		brk.AbandonGen(gen)
		o.SkippedReason = "任务已取消（等待执行槽位）"
		ReportPluginSkipped(ctx, "canceled")
		return
	}
	defer release()

	timeout := reg.Manifest.Timeout
	if timeout <= 0 {
		timeout = 120 * time.Second
	}
	n := reg.Manifest.ReviewN
	if task.ReviewN > 0 {
		n = task.ReviewN
	}
	if n = ClampReviewN(n); n > 1 {
		h.runSampled(ctx, o, reg, task, n, timeout, brk, gen, hook)
		return
	}
	h.runSingle(ctx, o, reg, task, timeout, brk, gen, hook)
}

// runSingle 单次 Harness 执行 + 熔断配对回报。
func (h harnessRunner) runSingle(ctx context.Context, o *Outcome, reg *Registration,
	task plugin.Task, timeout time.Duration, brk breaker.GenBreaker, gen uint64, hook OutcomeHook) {
	hr := h.harnessFor(reg)
	if hr == nil {
		o.Err = fmt.Errorf("harness: 插件 %q 无可用执行体", reg.Manifest.Name)
		brk.FailureGen(ctx, gen)
		ReportPluginFailure(ctx, reg.Manifest.Name)
		return
	}
	start := h.d.Now()
	res, err := h.execute(ctx, hr, harnessExecID(task, reg, ""), task, timeout)
	o.Duration = h.d.Now().Sub(start)
	if err == nil {
		var pr plugin.Result
		pr, err = harnessOutcome(res)
		if err == nil {
			o.Result = &pr
			o.Usage = pr.Usage
		}
	}
	o.Err = err
	switch {
	case err == nil:
		brk.SuccessGen(gen)
		if hook != nil {
			hook(*o)
		}
	case teardown(err, ctx):
		// 任务级取消不是执行体故障：Abandon 释放半开探测位。
		brk.AbandonGen(gen)
		o.SkippedReason = "任务已取消"
		h.d.log.Warn("argus.harness.canceled", "plugin", reg.Manifest.Name,
			"duration_ms", o.Duration.Milliseconds(), "error", err.Error())
	default:
		brk.FailureGen(ctx, gen)
		ReportPluginFailure(ctx, reg.Manifest.Name)
		h.d.log.Error("argus.harness.failed", "plugin", reg.Manifest.Name,
			"duration_ms", o.Duration.Milliseconds(), "error", err.Error())
	}
	plugin.ObsPluginDuration(ctx, reg.Manifest.Name, o.Duration)
}

// runSampled best-of-N：N 份独立 ExecutionID 并发执行，聚合语义复用
// aggregateSamples（与 native 路径同源）。
func (h harnessRunner) runSampled(ctx context.Context, o *Outcome, reg *Registration,
	task plugin.Task, n int, timeout time.Duration, brk breaker.GenBreaker, gen uint64, hook OutcomeHook) {
	hr := h.harnessFor(reg)
	if hr == nil {
		o.Err = fmt.Errorf("harness: 插件 %q 无可用执行体", reg.Manifest.Name)
		brk.FailureGen(ctx, gen)
		ReportPluginFailure(ctx, reg.Manifest.Name)
		return
	}
	start := h.d.Now()
	type sample struct {
		pr  plugin.Result
		err error
	}
	results := make([]sample, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		async.GoSafeLabeled("argus.dispatch.harness_sample", func() {
			defer wg.Done()
			res, err := h.execute(ctx, hr,
				harnessExecID(task, reg, fmt.Sprintf("s%d", i)), task, timeout)
			if err != nil {
				results[i].err = err
				return
			}
			results[i].pr, results[i].err = harnessOutcome(res)
		})
	}
	wg.Wait()
	o.Duration = h.d.Now().Sub(start)

	var ok []plugin.Result
	var failedStatus []plugin.ExecutionStatus
	canceled := false
	var lastErr error
	for _, r := range results {
		switch {
		case r.err == nil:
			ok = append(ok, r.pr)
		case teardown(r.err, ctx):
			canceled = true
			failedStatus = append(failedStatus, plugin.StatusFromError(r.err))
		default:
			lastErr = r.err
			failedStatus = append(failedStatus, plugin.StatusFromError(r.err))
		}
	}
	if len(ok) == 0 {
		if lastErr == nil && canceled {
			lastErr = context.Canceled
		}
		if canceled {
			brk.AbandonGen(gen)
			o.SkippedReason = "任务已取消"
		} else {
			brk.FailureGen(ctx, gen)
			ReportPluginFailure(ctx, reg.Manifest.Name)
			o.Err = lastErr
		}
		plugin.ObsPluginDuration(ctx, reg.Manifest.Name, o.Duration)
		return
	}
	agg := aggregateSamples(n, len(ok), ok, failedStatus)
	o.Result = &agg
	o.Usage = sumSampleUsage(ok)
	brk.SuccessGen(gen)
	result := "full"
	if len(ok) < n {
		result = "partial"
	}
	ReportBestOfN(ctx, reg.Manifest.Name, result)
	if hook != nil {
		hook(*o)
	}
	plugin.ObsPluginDuration(ctx, reg.Manifest.Name, o.Duration)
}

// execute Start → Result（带显式取消桥）。Result 用 WithoutCancel：执行已受理，
// 调用方断连只触发 Cancel，不能把在途执行判成未知结果。
func (h harnessRunner) execute(ctx context.Context, hr harness.Harness, execID string,
	task plugin.Task, timeout time.Duration) (harness.Result, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	req := harness.Request{
		ExecutionID: execID,
		AttemptID:   task.AttemptID,
		Task:        task,
		Timeout:     timeout,
	}
	if _, err := hr.Start(ctx, req); err != nil {
		return harness.Result{}, err
	}
	done := make(chan struct{})
	async.GoSafeLabeled("argus.dispatch.harness_cancel", func() {
		select {
		case <-ctx.Done():
			_, _ = hr.Cancel(context.Background(), execID)
		case <-done:
		}
	})
	defer close(done)
	return hr.Result(context.WithoutCancel(ctx), execID)
}

// harnessOutcome 把 Harness 终态转成 plugin.Result；失败/超时/不支持按
// typed error 返回（Dispatcher 的熔断与完备性门按状态分流）。
func harnessOutcome(res harness.Result) (plugin.Result, error) {
	pr := plugin.Result{
		Findings: res.Findings,
		Artifact: res.Artifacts,
		Notes:    res.Notes,
		Status:   res.Status,
		Coverage: res.Coverage,
	}
	if res.Usage.Reported {
		pr.Usage = &plugin.HarnessUsage{
			Reported:     true,
			InputTokens:  res.Usage.InputTokens,
			OutputTokens: res.Usage.OutputTokens,
			ToolCalls:    res.Usage.ToolCalls,
		}
	}
	switch res.Status {
	case plugin.StatusFailed, plugin.StatusTimeout, plugin.StatusUnsupported:
		msg := strings.TrimSpace(res.Error)
		if msg == "" {
			msg = "执行状态 " + string(res.Status)
		}
		return pr, plugin.NewExecutionError(res.Status, fmt.Errorf("%s", msg))
	case plugin.StatusCancelled:
		return pr, plugin.NewExecutionError(plugin.StatusCancelled, context.Canceled)
	}
	return pr, nil
}

// harnessExecID 执行身份：task + 插件 + 执行代次（+ best-of-N 采样后缀）。
// AttemptID 缺失时铸本地代次，保证重试不会命中上一代终态。
func harnessExecID(task plugin.Task, reg *Registration, suffix string) string {
	gen := strings.TrimSpace(task.AttemptID)
	if gen == "" {
		gen = fmt.Sprintf("local-%d", harnessExecSeq.Add(1))
	}
	id := fmt.Sprintf("%s:%s:%s", task.ID, reg.Manifest.Name, gen)
	// 同一任务内同一 Bot 可出现在多个工作流步骤：step id 必须进执行身份，
	// 否则两次 Start 会因摘要不同被判 ErrDuplicate。
	if step := strings.TrimSpace(task.Artifacts["workflow_step"]); step != "" {
		id += ":" + step
	}
	if suffix != "" {
		id += ":" + suffix
	}
	return id
}

// sumSampleUsage 汇总成功采样的自报用量；全未回报返回 nil（不补零）。
func sumSampleUsage(results []plugin.Result) *plugin.HarnessUsage {
	var out plugin.HarnessUsage
	for _, r := range results {
		if r.Usage == nil || !r.Usage.Reported {
			continue
		}
		out.Reported = true
		out.InputTokens += r.Usage.InputTokens
		out.OutputTokens += r.Usage.OutputTokens
		out.ToolCalls += r.Usage.ToolCalls
	}
	if !out.Reported {
		return nil
	}
	return &out
}
