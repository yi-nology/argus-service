package harness

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/oekit/concurrency/async"
	"github.com/oekit/pkg/errors"

	"github.com/yi-nology/argus/internal/plugin"
)

const (
	// 进程内执行记录/事件历史的保留上限。缺省值面向单实例多任务：终态执行
	// 保留 10 分钟供 Watch 补读，之后按 TTL 淘汰；事件按条数上限环形裁剪，
	// 过旧 cursor 订阅时由 Watch 发 EventTruncated 哨兵（不静默丢）。
	defaultMaxExecutions  = 256
	defaultMaxEvents      = 4096
	defaultRetention      = 10 * time.Minute
	defaultCancelDeadline = 5 * time.Second
	// defaultTimeoutGrace 超时后的强制收口宽限：插件不响应 ctx 时，Args 仍要
	// 能在有限时间内拿到终态，而不是无限等待一个已超时的执行体。
	defaultTimeoutGrace = 2 * time.Second

	fromPluginDoc = "FromPlugin 是进程内兼容包装：不探测外部依赖、不伪造用量；"
)

// Option PluginHarness 的可选配置（测试用小上限；生产用缺省）。
type Option func(*PluginHarness)

// WithLimits 设置执行记录数与单执行事件历史上限（<=0 回落缺省）。
func WithLimits(maxExecutions, maxEvents int) Option {
	return func(h *PluginHarness) {
		if maxExecutions > 0 {
			h.maxExecutions = maxExecutions
		}
		if maxEvents > 0 {
			h.maxEvents = maxEvents
		}
	}
}

// WithRetention 设置终态执行的保留时长（<=0 关闭 TTL 淘汰，仅测试/诊断使用）。
func WithRetention(d time.Duration) Option {
	return func(h *PluginHarness) { h.retention = d }
}

// WithCancelDeadline 设置 Cancel 后等待插件自行退出的宽限；超时强制落
// cancelled 终态（不依赖插件响应 ctx）。
func WithCancelDeadline(d time.Duration) Option {
	return func(h *PluginHarness) {
		if d > 0 {
			h.cancelDeadline = d
		}
	}
}

// WithClock 注入时钟（TTL/淘汰的确定性测试；生产 nil = time.Now）。
// @seam: no-reentry no-blocking panic-caller
func WithClock(now func() time.Time) Option {
	return func(h *PluginHarness) {
		if now != nil {
			h.now = now
		}
	}
}

// EventSink 执行事件持久化出口（V14-d，#348）：进程内环仍是 Watch 实时权威；
// 持久化供断连重连/换副本/进程重启后补读（GET /tasks/:taskId/events）。
// 实现方负责任务级单调 seq；返回错误只作观测——publish 不因追加失败阻断执行。
type EventSink interface {
	AppendExecEvent(ctx context.Context, taskID, typ string, payload []byte, at time.Time) error
}

// WithEventSink 注入执行事件持久化出口（nil = 不持久化，仅进程内环）。
func WithEventSink(sink EventSink) Option {
	return func(h *PluginHarness) { h.sink = sink }
}

// WithTimeoutGrace 设置超时后强制收口的宽限期（测试注入短值；<=0 用缺省）。
func WithTimeoutGrace(d time.Duration) Option {
	return func(h *PluginHarness) {
		if d > 0 {
			h.timeoutGrace = d
		}
	}
}

// PluginHarness 把现有 plugin.AgentPlugin 包成 Harness（B2 兼容层）。
//
// 零行为变更：dispatcher 仍走 AgentPlugin；本包装供 B3 委派模式与后续
// Bot Studio 按统一生命周期驱动。执行体不实现的能力按 false 声明，
// 不做「尽力而为」。
type PluginHarness struct {
	plugin plugin.AgentPlugin
	sink   EventSink

	maxExecutions  int
	maxEvents      int
	retention      time.Duration
	cancelDeadline time.Duration
	timeoutGrace   time.Duration
	now            func() time.Time

	mu    sync.Mutex
	execs map[string]*execution
}

// FromPlugin 包装一个 AgentPlugin；p 为 nil 时返回 nil（Registry 拒绝登记）。
func FromPlugin(p plugin.AgentPlugin, opts ...Option) *PluginHarness {
	if p == nil {
		return nil
	}
	h := &PluginHarness{
		plugin:         p,
		maxExecutions:  defaultMaxExecutions,
		maxEvents:      defaultMaxEvents,
		retention:      defaultRetention,
		cancelDeadline: defaultCancelDeadline,
		timeoutGrace:   defaultTimeoutGrace,
		now:            time.Now,
		execs:          make(map[string]*execution),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(h)
		}
	}
	return h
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

// Health 实现 Harness：实现 PluginProbe 的插件做真实探测；否则只报告
// 「已装配」（进程内包装无法替外部依赖背书，也不伪造 OK 语义）。
func (h *PluginHarness) Health(ctx context.Context) (Health, error) {
	if h == nil || h.plugin == nil {
		return Health{}, errors.New("harness: 包装未装配")
	}
	m := h.plugin.Manifest()
	if probe, ok := h.plugin.(PluginProbe); ok {
		if err := probe.Probe(ctx); err != nil {
			return Health{OK: false, Version: m.Version, Message: err.Error()}, nil
		}
		return Health{OK: true, Version: m.Version, Message: "探测通过"}, nil
	}
	return Health{OK: true, Version: m.Version, Message: fromPluginDoc}, nil
}

// Start 实现 Harness：ExecutionID + 请求摘要共同构成幂等键——同 ID 同请求
// 返回既有 Handle；同 ID 不同请求显式拒绝（不得复用旧执行结果）。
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
	digest := requestDigest(req)
	now := h.now()

	h.mu.Lock()
	if ex, ok := h.execs[id]; ok {
		if ex.digest != digest {
			h.mu.Unlock()
			return Handle{}, errors.Wrapf(ErrDuplicate,
				"harness: 执行 %q 已存在且请求摘要不一致（不接受不同请求复用执行）", id)
		}
		h.mu.Unlock()
		return ex.handle, nil
	}
	if err := h.reserveLocked(now); err != nil {
		h.mu.Unlock()
		return Handle{}, err
	}

	// 执行生命周期与调用方连接解耦：调用方断连由 RunViaHarness 显式 Cancel，
	// 不能让一次已受理的审查随 HTTP/SSE 连接一起消失。
	if ctx == nil {
		ctx = context.Background()
	}
	baseCtx, baseCancel := context.WithCancel(context.WithoutCancel(ctx))
	runCtx, cancel := baseCtx, baseCancel
	if req.Timeout > 0 {
		timeoutCtx, timeoutCancel := context.WithTimeout(baseCtx, req.Timeout)
		runCtx = timeoutCtx
		cancel = func() { timeoutCancel(); baseCancel() }
	}
	ex := &execution{
		handle: Handle{
			ExecutionID: id,
			AttemptID:   req.AttemptID,
			SessionID:   req.SessionID,
		},
		digest:    digest,
		cancel:    cancel,
		maxEvents: h.maxEvents,
		now:       h.now,
		taskID:    req.Task.ID,
		sink:      h.sink,
		// 持久化用不随调用方取消的 ctx（保留租户等值），断连也把已产生的事件落完。
		recordCtx: context.WithoutCancel(ctx),
		state: State{
			Handle:    Handle{ExecutionID: id, AttemptID: req.AttemptID, SessionID: req.SessionID},
			Status:    "", // 尚未终态
			StartedAt: now,
		},
		notify: make(chan struct{}),
		done:   make(chan struct{}),
	}
	h.execs[id] = ex
	h.mu.Unlock()

	// 超时强制收口：ctx 超时后若插件仍不退出，宽限期到点落 timeout 终态，
	// 保证 Result/Watch 的消费者不会被无响应插件永久挂住。
	if req.Timeout > 0 {
		ex.armTimer(req.Timeout+h.timeoutGrace, plugin.StatusTimeout,
			fmt.Errorf("harness: 执行 %q 超时（%s）且未在宽限期内退出", id, req.Timeout))
	}

	ex.publish(EventStarted, nil)
	task := req.Task
	if manifest.Capabilities.SessionResume {
		task.SessionID = req.SessionID
	}
	async.GoSafeLabeled("argus.harness.run", func() { h.run(runCtx, ex, task) })
	return ex.handle, nil
}
