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

const (
	watchBuffer   = 256
	fromPluginDoc = "FromPlugin 是进程内兼容包装：不探测外部依赖、不伪造用量；"
)

// PluginHarness 把现有 plugin.AgentPlugin 包成 Harness（B2 兼容层）。
//
// 零行为变更：dispatcher 仍走 AgentPlugin；本包装供 B3 委派模式与后续
// Bot Studio 按统一生命周期驱动。执行体不实现的能力按 false 声明，
// 不做「尽力而为」。
type PluginHarness struct {
	plugin plugin.AgentPlugin

	mu    sync.Mutex
	execs map[string]*execution
}

// FromPlugin 包装一个 AgentPlugin；p 为 nil 时返回 nil（Registry 拒绝登记）。
func FromPlugin(p plugin.AgentPlugin) *PluginHarness {
	if p == nil {
		return nil
	}
	return &PluginHarness{plugin: p, execs: make(map[string]*execution)}
}

// Describe 实现 Harness：能力默认 + 可选接口探测。
func (h *PluginHarness) Describe(context.Context) (Manifest, error) {
	if h == nil || h.plugin == nil {
		return Manifest{}, errors.New("harness: 包装未装配")
	}
	m := h.plugin.Manifest()
	caps := Capabilities{
		StructuredOutput: true,
		Cancellation:     true,
		ArtifactOutput:   true,
	}
	if _, ok := h.plugin.(StreamingPlugin); ok {
		caps.Streaming = true
	}
	if sr, ok := h.plugin.(SessionResumer); ok && sr.SupportsSessionResume() {
		caps.SessionResume = true
	}
	if m.Kind == plugin.KindRemote && m.Protocol == plugin.ProtocolMCP {
		caps.MCP = true
	}
	if len(m.Skills) > 0 {
		caps.Skills = true
	}
	return Manifest{
		Name:         m.Name,
		Version:      m.Version,
		Kind:         string(m.Kind),
		Capabilities: caps,
	}, nil
}

// Health 实现 Harness：进程内包装不探测外部依赖（装配期不可用由 bootstrap
// 的 Unavailable 面负责）；此处只报告已装配。
func (h *PluginHarness) Health(context.Context) (Health, error) {
	if h == nil || h.plugin == nil {
		return Health{}, errors.New("harness: 包装未装配")
	}
	m := h.plugin.Manifest()
	return Health{OK: true, Version: m.Version, Message: fromPluginDoc}, nil
}

// Start 实现 Harness：ExecutionID 幂等；Cancel 先到则终态为 cancelled。
func (h *PluginHarness) Start(ctx context.Context, req Request) (Handle, error) {
	if h == nil || h.plugin == nil {
		return Handle{}, errors.New("harness: 包装未装配")
	}
	id := strings.TrimSpace(req.ExecutionID)
	if id == "" {
		return Handle{}, errors.New("harness: ExecutionID 为空（幂等键必填）")
	}
	manifest, err := h.Describe(ctx)
	if err != nil {
		return Handle{}, err
	}
	if req.SessionID != "" && !manifest.Capabilities.SessionResume {
		return Handle{}, errors.Wrapf(ErrUnsupported,
			"harness: %s 不支持会话续跑，SessionID 不能非空", manifest.Name)
	}

	h.mu.Lock()
	if h.execs == nil {
		h.execs = make(map[string]*execution)
	}
	if ex, ok := h.execs[id]; ok {
		h.mu.Unlock()
		return ex.handle, nil
	}
	runCtx, cancel := context.WithCancel(ctx)
	if req.Timeout > 0 {
		var timeoutCancel context.CancelFunc
		runCtx, timeoutCancel = context.WithTimeout(runCtx, req.Timeout)
		base := cancel
		cancel = func() { timeoutCancel(); base() }
	}
	ex := &execution{
		handle: Handle{
			ExecutionID: id,
			AttemptID:   req.AttemptID,
			SessionID:   req.SessionID,
		},
		cancel: cancel,
		state: State{
			Handle:    Handle{ExecutionID: id, AttemptID: req.AttemptID, SessionID: req.SessionID},
			Status:    "", // 尚未终态
			StartedAt: time.Now(),
		},
		notify: make(chan struct{}),
		done:   make(chan struct{}),
	}
	h.execs[id] = ex
	h.mu.Unlock()

	ex.publish(EventStarted, nil)
	task := req.Task
	if manifest.Capabilities.SessionResume {
		task.SessionID = req.SessionID
	}
	async.GoSafe(func() { h.run(runCtx, ex, task) })
	return ex.handle, nil
}

func (h *PluginHarness) run(ctx context.Context, ex *execution, task plugin.Task) {
	defer func() {
		if r := recover(); r != nil {
			ex.complete(plugin.Result{}, fmt.Errorf("插件 panic: %v", r))
		}
	}()
	var res plugin.Result
	var err error
	if sp, ok := h.plugin.(StreamingPlugin); ok {
		res, err = sp.InvokeStream(ctx, task, func(ev Event) { ex.publish(EventOutput, ev.Payload) })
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
	ex.mu.Unlock()
	ex.cancel()
	return true, nil
}

// Result 实现 Harness：非终态阻塞至终态或 ctx 结束。
func (h *PluginHarness) Result(ctx context.Context, executionID string) (Result, error) {
	ex, err := h.execution(executionID)
	if err != nil {
		return Result{}, err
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
// 重放后转实时；终态且追平后关闭 channel。
func (h *PluginHarness) Watch(ctx context.Context, executionID, cursor string) (<-chan Event, error) {
	ex, err := h.execution(executionID)
	if err != nil {
		return nil, err
	}
	out := make(chan Event, watchBuffer)
	async.GoSafe(func() {
		defer close(out)
		last := parseCursor(cursor)
		for {
			ex.mu.Lock()
			batch := make([]Event, 0, len(ex.events))
			for _, ev := range ex.events {
				if ev.Seq > last {
					batch = append(batch, ev)
				}
			}
			total := int64(len(ex.events))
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
	h.mu.Lock()
	defer h.mu.Unlock()
	ex, ok := h.execs[id]
	if !ok {
		return nil, errors.Wrapf(ErrNotFound, "harness: 执行 %q 不存在", id)
	}
	return ex, nil
}

// execution 单次执行的内存记录（进程内包装）。
type execution struct {
	handle Handle
	cancel context.CancelFunc

	mu       sync.Mutex
	state    State
	result   Result
	events   []Event
	notify   chan struct{}
	done     chan struct{}
	finished bool
	canceled bool
}

func (ex *execution) complete(res plugin.Result, err error) {
	ex.mu.Lock()
	defer ex.mu.Unlock()
	if ex.finished {
		return
	}
	status := res.Status.OrCompleted()
	if err != nil {
		status = plugin.StatusFromError(err)
	}
	if ex.canceled {
		status = plugin.StatusCancelled
		if err == nil {
			err = context.Canceled
		}
	}
	result := Result{
		Status:    status,
		Findings:  res.Findings,
		Coverage:  res.Coverage,
		Artifacts: res.Artifact,
		Notes:     res.Notes,
	}
	if err != nil {
		result.Error = err.Error()
	}
	ex.state.Status = status
	ex.state.EndedAt = time.Now()
	ex.state.Error = result.Error
	ex.result = result

	evType := EventFailed
	if err == nil && (status == plugin.StatusCompleted || status == plugin.StatusPartial) {
		evType = EventFinished
	}
	ex.appendLocked(evType, nil)
	ex.finished = true
	close(ex.done)
	ex.signalLocked()
}

func (ex *execution) publish(typ string, payload []byte) {
	ex.mu.Lock()
	ex.appendLocked(typ, payload)
	ex.signalLocked()
	ex.mu.Unlock()
}

func (ex *execution) appendLocked(typ string, payload []byte) {
	ex.events = append(ex.events, Event{
		Seq:     int64(len(ex.events) + 1),
		Type:    typ,
		At:      time.Now(),
		Payload: payload,
	})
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
