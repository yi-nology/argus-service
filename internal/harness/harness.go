// Package harness 外部/进程内审查执行体的**生命周期契约**（V11 B2）。
//
// 边界：Harness 与 Native Agent Loop 是不同执行模型——本包只定「启动 / 查询 /
// 事件 / 取消 / 结果」的共同语义，不把所有执行体塞进 agentloop；判据（状态
// 词表、完备性、取消/超时）来自 internal/plugin，本包不另造。
//
// 执行身份：ExecutionID 是调用方给的幂等键（重复 Start 同 ID 返回既有 Handle，
// 不重复执行）；AttemptID/SessionID 可选透传；ExternalSessionID 归执行体。
//
// 本包只给契约与进程内兼容包装（FromPlugin）；真实 Harness 适配器（Codex/
// Claude Code/OpenCode/ACPX）在 B2-b/B3 接入。
package harness

import (
	"context"
	"time"

	"github.com/oekit/pkg/errors"

	"github.com/yi-nology/argus/internal/domain"
	"github.com/yi-nology/argus/internal/plugin"
)

// 隔离等级词表（与 kernel backend.Isolation 同语义，字符串化留给展示面）。
const (
	IsolationNone      = "none"
	IsolationProcess   = "process"
	IsolationContainer = "container"
	IsolationVM        = "vm"
)

// 事件类型词表（有界缓冲；终端事件 finished/failed 不被静默丢弃）。
const (
	EventStarted  = "started"
	EventOutput   = "output"
	EventTool     = "tool"
	EventFinished = "finished"
	EventFailed   = "failed"
	// EventTruncated 事件历史被保留上限裁剪后，Watch 从过期 cursor 订阅时的
	// 哨兵事件：Payload 为 {"dropped":N}，Seq 是最后一条被丢弃事件的序号。
	EventTruncated = "truncated"
)

var (
	// ErrNotFound 执行 ID 不存在。
	ErrNotFound = errors.New("harness: 执行不存在")
	// ErrDuplicate 同一 ExecutionID 被重复注册（不同执行体冲突）。
	ErrDuplicate = errors.New("harness: 执行 ID 重复")
	// ErrUnsupported 请求能力不被该执行体支持。
	ErrUnsupported = errors.New("harness: 请求能力不被支持")
	// ErrCapacity 进程内执行记录达到上限且无可淘汰的终态执行。
	ErrCapacity = errors.New("harness: 执行容量已满")
)

// Manifest 执行体自述。
type Manifest struct {
	Name         string
	Version      string
	Vendor       string
	Kind         string // builtin|cli|acpx|remote|...
	Capabilities Capabilities
}

// Capabilities 执行体能力矩阵（能力不足时调用方显式拒绝，不静默降级）。
type Capabilities struct {
	StructuredOutput bool
	Streaming        bool
	Cancellation     bool
	SessionResume    bool
	ToolExecution    bool
	TestExecution    bool
	NativeReview     bool
	MCP              bool
	Skills           bool
	UsageReporting   bool
	ArtifactOutput   bool
	IsolationLevel   string // none|process|container|vm；空 = 未声明
}

// Request 一次启动请求。
type Request struct {
	// ExecutionID 幂等键（必填）：重复 Start 同 ID 返回既有 Handle。
	ExecutionID string
	// AttemptID 可选：调用方的尝试标识（重试/接管的归属面）。
	AttemptID string
	// Task 审查任务（内含 PR/Diff/Requirement/Budget 等）。
	Task plugin.Task
	// Prompt 可选：delegated 模式的额外指令（FromPlugin 包装不消费）。
	Prompt string
	// SessionID 可选：仅 SessionResume=true 的执行体接受非空值。
	SessionID string
	// Timeout 单次执行超时（0 = 由执行体/任务决定）。
	Timeout time.Duration
}

// Handle 启动后返回的执行身份。
type Handle struct {
	ExecutionID       string
	AttemptID         string
	SessionID         string
	ExternalSessionID string
}

// State 执行状态快照。
type State struct {
	Handle
	Status    plugin.ExecutionStatus
	StartedAt time.Time
	EndedAt   time.Time
	Error     string
}

// Event 执行事件（有界缓冲；Seq 从 1 单调递增）。
type Event struct {
	Seq     int64
	Type    string
	At      time.Time
	Payload []byte
}

// Usage 外部用量；Reported=false 表示执行体未回报（不是 0）。
type Usage struct {
	Reported     bool
	InputTokens  int64
	OutputTokens int64
	ToolCalls    int64
}

// Result 终态结果。
type Result struct {
	Status    plugin.ExecutionStatus
	Findings  []domain.Finding
	Coverage  *plugin.Coverage
	Usage     Usage
	Artifacts map[string]string
	Notes     string
	Error     string
}

// Health 健康检查结果。
type Health struct {
	OK      bool
	Version string
	Message string
}

// Harness 审查执行体的生命周期契约。
type Harness interface {
	// Describe 自述身份与能力。
	Describe(ctx context.Context) (Manifest, error)
	// Health 健康检查（二进制/凭证/协议可用性）。
	Health(ctx context.Context) (Health, error)
	// Start 启动一次执行；同 ExecutionID 幂等返回既有 Handle。
	Start(ctx context.Context, req Request) (Handle, error)
	// Get 查询状态；不存在返回 ErrNotFound。
	Get(ctx context.Context, executionID string) (State, error)
	// Watch 订阅事件；cursor 是最后消费的 Seq（空/非法 = 从头）。
	Watch(ctx context.Context, executionID, cursor string) (<-chan Event, error)
	// Cancel 取消执行；返回是否真的取消了在途执行。
	Cancel(ctx context.Context, executionID string) (bool, error)
	// Result 等待终态并返回结果；非终态时阻塞至终态或 ctx 结束。
	Result(ctx context.Context, executionID string) (Result, error)
}

// StreamingPlugin 可选流式接口：实现它的 AgentPlugin 在 FromPlugin 下声明
// Streaming=true，并由 Start 走 InvokeStream（事件经 Watch 透出）。
type StreamingPlugin interface {
	InvokeStream(ctx context.Context, task plugin.Task, onEvent func(Event)) (plugin.Result, error)
}

// SessionResumer 可选续跑声明：实现且返回 true 的插件在 FromPlugin 下声明
// SessionResume=true；非空 SessionID 才会透传给 Task.SessionID。
type SessionResumer interface {
	SupportsSessionResume() bool
}

// PluginProbe 可选健康探测：实现它的插件在 FromPlugin.Health 下被真实探测
// （二进制/凭证/端点），未实现则只能报告「已装配」——不伪造外部可用性。
type PluginProbe interface {
	Probe(ctx context.Context) error
}
