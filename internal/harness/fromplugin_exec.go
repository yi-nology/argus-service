// fromplugin_exec.go —— PluginHarness 的执行记录、生命周期查询与资源回收
// （V13.1：TTL/容量/事件上限/Cancel 与超时强制终态）。
package harness

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/oekit/concurrency/async"
	"github.com/oekit/pkg/errors"

	"github.com/yi-nology/argus/internal/plugin"
)

// watchBuffer 订阅 channel 的缓冲（只影响单次 Watch 的背压，不限制历史）。
const watchBuffer = 256

func (h *PluginHarness) run(ctx context.Context, ex *execution, task plugin.Task) {
	defer func() {
		if r := recover(); r != nil {
			ex.complete(plugin.Result{}, fmt.Errorf("插件 panic: %w", errors.Recovered(r)))
		}
	}()
	var res plugin.Result
	var err error
	if sp, ok := h.plugin.(StreamingPlugin); ok {
		res, err = sp.InvokeStream(ctx, task, func(ev Event) {
			// 事件类型由执行体给出（tool/output/...）；空类型按 output 兼容。
			typ := strings.TrimSpace(ev.Type)
			if typ == "" {
				typ = EventOutput
			}
			ex.publish(typ, ev.Payload)
		})
	} else {
		res, err = h.plugin.Invoke(ctx, task)
	}
	ex.complete(res, err)
}

// Get 实现 Harness。
func (h *PluginHarness) Get(_ context.Context, executionID string) (State, error) {
	ex, err := h.execution(executionID)
	if err != nil {
		return State{}, err
	}
	ex.mu.Lock()
	defer ex.mu.Unlock()
	return ex.state, nil
}

// Cancel 实现 Harness：完成先到返回 false；Cancel 先到则终态强制 cancelled。
// 宽限期到点仍未退出时由定时器强制落终态（不依赖插件配合）。
func (h *PluginHarness) Cancel(_ context.Context, executionID string) (bool, error) {
	ex, err := h.execution(executionID)
	if err != nil {
		return false, err
	}
	ex.mu.Lock()
	if ex.finished {
		ex.mu.Unlock()
		return false, nil
	}
	ex.canceled = true
	// 锁内捕获 cancel 再解锁调用：finish 会在锁内置 ex.cancel=nil 并在解锁后
	// 调用它（fromplugin_exec.go finish）。锁外直读 ex.cancel 既与 finish 的
	// 置空构成数据竞争，又可能在交错窗口拿到 nil 后发起 nil 函数调用 panic；
	// 捕获到局部变量即与 finish 解耦（context.CancelFunc 幂等，重复调用安全）。
	cancel := ex.cancel
	ex.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	ex.armTimer(h.cancelDeadline, plugin.StatusCancelled, context.Canceled)
	return true, nil
}

// Result 实现 Harness：非终态阻塞至终态或 ctx 结束。
func (h *PluginHarness) Result(ctx context.Context, executionID string) (Result, error) {
	ex, err := h.execution(executionID)
	if err != nil {
		return Result{}, err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	select {
	case <-ex.done:
	case <-ctx.Done():
		return Result{}, ctx.Err()
	}
	ex.mu.Lock()
	defer ex.mu.Unlock()
	return ex.result, nil
}

// Watch 实现 Harness：cursor 是最后消费的 Seq（空/非法 = 从头），从 cursor+1
// 重放后转实时；终态且追平后关闭 channel。cursor 落在已裁剪区间时先发
// EventTruncated 哨兵（Payload 含丢弃条数），不静默跳号。
func (h *PluginHarness) Watch(ctx context.Context, executionID, cursor string) (<-chan Event, error) {
	ex, err := h.execution(executionID)
	if err != nil {
		return nil, err
	}
	out := make(chan Event, watchBuffer)
	async.GoSafeLabeled("argus.harness.watch", func() {
		defer close(out)
		last := parseCursor(cursor)
		for {
			// 时钟访问器不进锁：接缝可能由宿主注入（重入/阻塞都会放大锁风险）。
			nowAt := ex.now()
			ex.mu.Lock()
			batch := make([]Event, 0, len(ex.events)+1)
			if ex.droppedBefore > 0 && last < ex.droppedBefore {
				batch = append(batch, Event{
					Seq:     ex.droppedBefore,
					Type:    EventTruncated,
					At:      nowAt,
					Payload: []byte(fmt.Sprintf(`{"dropped":%d}`, ex.droppedBefore-last)),
				})
				last = ex.droppedBefore
			}
			for _, ev := range ex.events {
				if ev.Seq > last {
					batch = append(batch, ev)
				}
			}
			total := ex.nextSeq
			finished := ex.finished
			notify := ex.notify
			ex.mu.Unlock()

			for _, ev := range batch {
				select {
				case out <- ev:
					last = ev.Seq
				case <-ctx.Done():
					return
				}
			}
			if finished && last >= total {
				return
			}
			select {
			case <-notify:
			case <-ctx.Done():
				return
			}
		}
	})
	return out, nil
}

func (h *PluginHarness) execution(executionID string) (*execution, error) {
	if h == nil {
		return nil, errors.New("harness: 包装未装配")
	}
	id := strings.TrimSpace(executionID)
	nowAt := h.now()
	h.mu.Lock()
	defer h.mu.Unlock()
	h.pruneLocked(nowAt)
	ex, ok := h.execs[id]
	if !ok {
		return nil, errors.Wrapf(ErrNotFound, "harness: 执行 %q 不存在", id)
	}
	return ex, nil
}

// reserveLocked 在插入新执行前腾出容量：先按 TTL 清理终态执行，再淘汰
// 最老的终态执行；仍无空位则 ErrCapacity（fail-closed，不静默覆盖在途执行）。
func (h *PluginHarness) reserveLocked(now time.Time) error {
	h.pruneLocked(now)
	if len(h.execs) < h.maxExecutions {
		return nil
	}
	var oldestID string
	var oldest time.Time
	for id, ex := range h.execs {
		ex.mu.Lock()
		finished, at := ex.finished, ex.finishedAt
		ex.mu.Unlock()
		if !finished {
			continue
		}
		if oldestID == "" || at.Before(oldest) {
			oldestID, oldest = id, at
		}
	}
	if oldestID != "" {
		delete(h.execs, oldestID)
	}
	if len(h.execs) < h.maxExecutions {
		return nil
	}
	return errors.Wrapf(ErrCapacity, "harness: 执行记录达上限 %d 且无可淘汰终态", h.maxExecutions)
}

// pruneLocked 删除超过保留期的终态执行（h.mu 持有；execution.mu 短暂持有）。
func (h *PluginHarness) pruneLocked(now time.Time) {
	if h.retention <= 0 {
		return
	}
	for id, ex := range h.execs {
		ex.mu.Lock()
		finished, at := ex.finished, ex.finishedAt
		ex.mu.Unlock()
		if finished && now.Sub(at) > h.retention {
			delete(h.execs, id)
		}
	}
}

// execution 单次执行的内存记录（进程内包装）。
type execution struct {
	handle Handle
	digest string
	cancel context.CancelFunc

	maxEvents int
	now       func() time.Time
	// V14-d 持久化出口（best-effort）：taskID 为空或 sink nil 时跳过。
	taskID    string
	sink      EventSink
	recordCtx context.Context

	mu            sync.Mutex
	state         State
	result        Result
	events        []Event
	nextSeq       int64
	droppedBefore int64
	notify        chan struct{}
	done          chan struct{}
	timers        []*time.Timer
	finished      bool
	finishedAt    time.Time
	canceled      bool
}

func (ex *execution) complete(res plugin.Result, err error) {
	status := res.Status.OrCompleted()
	if err != nil {
		status = plugin.StatusFromError(err)
	}
	ex.finish(status, res, err)
}

// finish 落终态（幂等）。强制收口（超时/Cancel 宽限）与插件自然返回可能
// 并发到达，先到者生效。
func (ex *execution) finish(status plugin.ExecutionStatus, res plugin.Result, err error) {
	nowAt := ex.now()
	ex.mu.Lock()
	if ex.finished {
		ex.mu.Unlock()
		return
	}
	if ex.canceled {
		status = plugin.StatusCancelled
		if err == nil {
			err = context.Canceled
		}
	}
	if status == "" {
		status = plugin.StatusCompleted
	}
	result := Result{
		Status:    status,
		Findings:  res.Findings,
		Coverage:  res.Coverage,
		Artifacts: res.Artifact,
		Notes:     res.Notes,
		Usage:     usageFromPlugin(res.Usage),
	}
	if err != nil {
		result.Error = err.Error()
	}
	ex.state.Status = status
	ex.state.EndedAt = nowAt
	ex.state.Error = result.Error
	ex.result = result

	evType := EventFailed
	if err == nil && (status == plugin.StatusCompleted || status == plugin.StatusPartial) {
		evType = EventFinished
	}
	ev := ex.appendLocked(evType, nil, nowAt)
	ex.finished = true
	ex.finishedAt = ex.state.EndedAt
	for _, t := range ex.timers {
		t.Stop()
	}
	ex.timers = nil
	cancel := ex.cancel
	ex.cancel = nil
	close(ex.done)
	ex.signalLocked()
	ex.recordLocked(ev)
	ex.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// armTimer 注册强制收口定时器；执行已终态时立即取消。
func (ex *execution) armTimer(d time.Duration, status plugin.ExecutionStatus, err error) {
	if d <= 0 {
		return
	}
	t := time.AfterFunc(d, func() { ex.finish(status, plugin.Result{}, err) })
	ex.mu.Lock()
	if ex.finished {
		ex.mu.Unlock()
		t.Stop()
		return
	}
	ex.timers = append(ex.timers, t)
	ex.mu.Unlock()
}

func (ex *execution) publish(typ string, payload []byte) {
	nowAt := ex.now()
	ex.mu.Lock()
	ev := ex.appendLocked(typ, payload, nowAt)
	ex.signalLocked()
	ex.recordLocked(ev)
	ex.mu.Unlock()
}

// recordLocked 持久化事件（V14-d）：best-effort——追加失败不影响环内事件与执行
// （装配层 sink 记告警），taskID 为空（非任务执行）或无 sink 直接跳过。
func (ex *execution) recordLocked(ev Event) {
	if ex.sink == nil || ex.taskID == "" {
		return
	}
	_ = ex.sink.AppendExecEvent(ex.recordCtx, ex.taskID, ev.Type, ev.Payload, ev.At)
}

// appendLocked 追加事件并按上限环形裁剪：终态事件在尾部，永远不会被裁掉。
func (ex *execution) appendLocked(typ string, payload []byte, at time.Time) Event {
	ex.nextSeq++
	ev := Event{
		Seq:     ex.nextSeq,
		Type:    typ,
		At:      at,
		Payload: payload,
	}
	ex.events = append(ex.events, ev)
	if limit := ex.maxEvents; limit > 0 && len(ex.events) > limit {
		drop := len(ex.events) - limit
		ex.droppedBefore = ex.events[drop-1].Seq
		rest := make([]Event, limit)
		copy(rest, ex.events[drop:])
		ex.events = rest
	}
	return ev
}

func (ex *execution) signalLocked() {
	close(ex.notify)
	ex.notify = make(chan struct{})
}

func parseCursor(s string) int64 {
	n, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	if err != nil || n < 0 {
		return 0
	}
	return n
}
