// execution.go —— 审查执行状态词表（V11 B1 单一词表）。
//
// 状态回答「这次执行完成到什么程度」，与 findings 数量无关：
// 空状态按 completed 解释（存量适配器/第三方插件兼容）；四类内建适配器
// 必须显式落状态。
//
// 与 kernel `delegate` 的关系：Argus 不 import 执行器的 Lifecycle 类型，
// 只在对齐词表（completed/partial/failed/timeout/cancelled/unsupported/
// uncertain）。delegated 模式下 envelope 的 status 值直接复用本词表。
package plugin

import (
	"context"

	"github.com/oekit/pkg/errors"
)

// ExecutionStatus 审查执行状态。
type ExecutionStatus string

const (
	// StatusCompleted 声明范围内完整执行。
	StatusCompleted ExecutionStatus = "completed"
	// StatusPartial 有有效产出，但覆盖不完整（必须能说出缺什么）。
	StatusPartial ExecutionStatus = "partial"
	// StatusFailed 执行失败，无可用结果。
	StatusFailed ExecutionStatus = "failed"
	// StatusTimeout 超时；有挽救产出时调用方应按 partial 返回。
	StatusTimeout ExecutionStatus = "timeout"
	// StatusCancelled 任务/用户取消。
	StatusCancelled ExecutionStatus = "cancelled"
	// StatusUnsupported 请求能力不被执行体支持，显式拒绝。
	StatusUnsupported ExecutionStatus = "unsupported"
	// StatusUncertain 外部提交结果未知（对账中；V14 启用）。
	StatusUncertain ExecutionStatus = "uncertain"
)

// Valid 报告状态是否在词表内（空状态不在此列，见 OrCompleted）。
func (s ExecutionStatus) Valid() bool {
	switch s {
	case StatusCompleted, StatusPartial, StatusFailed, StatusTimeout,
		StatusCancelled, StatusUnsupported, StatusUncertain:
		return true
	default:
		return false
	}
}

// OrCompleted 把空状态解释为 completed（存量兼容）。
func (s ExecutionStatus) OrCompleted() ExecutionStatus {
	if s == "" {
		return StatusCompleted
	}
	return s
}

// IsIncomplete 报告是否不是完整完成（空状态 = completed）。
func IsIncomplete(s ExecutionStatus) bool {
	return s.OrCompleted() != StatusCompleted
}

// statusRank 聚合展示用的确定性序（仅用于选「最差」，不参与 R5 严重度）。
// failed > timeout > unsupported > cancelled > uncertain > partial > completed。
func statusRank(s ExecutionStatus) int {
	switch s.OrCompleted() {
	case StatusCompleted:
		return 0
	case StatusPartial:
		return 1
	case StatusUncertain:
		return 2
	case StatusCancelled:
		return 3
	case StatusUnsupported:
		return 4
	case StatusTimeout:
		return 5
	case StatusFailed:
		return 6
	default:
		return 6 // 词表外按最差处理（fail-closed）
	}
}

// WorstStatus 返回两个状态里更差的一个（确定性序见 statusRank）。
//
// 空状态按 completed 解释；词表外状态按 failed 处理。同级取 a。
func WorstStatus(a, b ExecutionStatus) ExecutionStatus {
	if statusRank(b) > statusRank(a) {
		return b.OrCompleted()
	}
	return a.OrCompleted()
}

// ExecutionError 带执行状态的错误：调用方按状态分流（超时重试 / 取消放弃 /
// 失败改需求），而不是在错误串里嗅探。
type ExecutionError struct {
	Status ExecutionStatus
	Err    error
}

// Error 实现 error。
func (e *ExecutionError) Error() string {
	if e == nil {
		return ""
	}
	if e.Err == nil {
		return string(e.Status)
	}
	return e.Err.Error()
}

// Unwrap 实现 errors.Is/As。
func (e *ExecutionError) Unwrap() error { return e.Err }

// NewExecutionError 构造带状态的错误；状态词表外的值按 failed 处理（fail-closed）。
func NewExecutionError(status ExecutionStatus, err error) error {
	if status != "" && !status.Valid() {
		status = StatusFailed
	}
	if err == nil {
		err = errors.New("执行失败")
	}
	return &ExecutionError{Status: status.OrCompleted(), Err: err}
}

// StatusFromError 从错误里取执行状态：typed → context 哨兵 → failed。
//
// err == nil 返回空状态（没有失败，不代表 completed——调用方按 Result.Status
// 或 OrCompleted 解释）。
func StatusFromError(err error) ExecutionStatus {
	if err == nil {
		return ""
	}
	var ee *ExecutionError
	if errors.As(err, &ee) {
		return ee.Status.OrCompleted()
	}
	switch {
	case errors.Is(err, context.Canceled):
		return StatusCancelled
	case errors.Is(err, context.DeadlineExceeded):
		return StatusTimeout
	default:
		return StatusFailed
	}
}

// Coverage 审查覆盖范围（nil = 未知，不因 nil 单独失败）。
type Coverage struct {
	FilesTotal    int      `json:"files_total"`
	FilesReviewed int      `json:"files_reviewed"`
	FilesSkipped  []string `json:"files_skipped,omitempty"`
	Truncated     bool     `json:"truncated,omitempty"`
}

// Gap 报告覆盖是否有缺口（reviewed < total 或 truncated）。
func (c *Coverage) Gap() (bool, string) {
	if c == nil {
		return false, ""
	}
	if c.Truncated {
		return true, "结果被截断"
	}
	if c.FilesReviewed < c.FilesTotal {
		return true, "覆盖不完整"
	}
	return false, ""
}
