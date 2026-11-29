// errcode —— API 错误码表（D3）。
//
// 背景：边界此前只有 HTTP status + 中文 message，调用方**没法程序化判因**——
// 前端只能字符串匹配，第三方集成只能瞎猜。oekit 的 errors.BizError 早已支持
// BizCode/HTTPCode，缺的是一份**命名的**错误码表与一致性使用。
//
// 两轨制：**名字**（merge.head_mismatch）是给人看的稳定标识；**整数码**
// （20002）是 BizError 实际携带、进信封 `code`/`biz_code` 的机器契约。
// 两者互为映射，新码只增不改不删。
//
// 纪律：
//   - 整数码按域分段（1e4 任务 / 2e4 受控写 / 3e4 审批 / 4e4 权限 /
//     5e4 预算 / 6e4 意见 / 7e4 集成），段内顺序即登记顺序；
//   - message 面向人、code 面向机器，不要把码塞进 message；
//   - 新增错误情形登记此处，不要在 handler 里现编。
//
// 用法（service 层）：
//
//	mw.Fail(ctx, c, errcode.New(errcode.MergeHeadMismatch, "head 已变更，需重新预检"))
//
// 信封形如 {"code":20002,"data":null,"message":"...","trace_id":"..."}，
// HTTP 状态码由 HTTPStatusOf 决定。

// Package errcode —— API 错误码表（D3）：名字↔整数双轨的稳定契约。
package errcode

import (
	oekiterrors "github.com/oekit/pkg/errors"
)

// 错误码（名字 → 整数）。分域分段，只增不改不删。
const (
	// —— 1e4 任务域 ——
	TaskNotFound       = "task.not_found"       // 10001 任务不存在或不在授权范围
	TaskConflict       = "task.conflict"        // 10002 同 PR 已有在飞任务（幂等去重）
	TaskKindUnknown    = "task.kind_unknown"    // 10003 任务类型不在白名单
	TaskCoordsInvalid  = "task.coords_invalid"  // 10004 平台/坐标非法（防注入）
	TaskNotCancellable = "task.not_cancellable" // 10005 已终态，无法取消

	// —— 2e4 受控写域（安全面，判因价值最高）——
	MergeNotEligible    = "merge.not_eligible"     // 20001 资格门未过（细节见 checks）
	MergeHeadMismatch   = "merge.head_mismatch"    // 20002 expected_remote_head 与远端不符（TOCTOU）
	MergeOpNotFound     = "merge.op_not_found"     // 20003 操作单不存在
	MergeOpStateInvalid = "merge.op_state_invalid" // 20004 操作单不在可确认状态
	PushHeadMismatch    = "push.head_mismatch"     // 20005 受控推送 head 绑定失效
	PushNotReady        = "push.not_ready"         // 20006 尚未进入 await_confirm

	// —— 3e4 审批域 ——
	ApprovalRequired = "approval.required"        // 30001 高危修复缺审批票，fail-closed
	ApprovalNotFound = "approval.not_found"       // 30002
	ApprovalDecided  = "approval.already_decided" // 30003 已裁决，不可重复

	// —— 4e4 权限域 ——
	Forbidden     = "auth.forbidden"      // 40001 已认证但权限不足
	Unauthorized  = "auth.unauthorized"   // 40002 未认证（凭证缺失/失效）
	RateLimited   = "auth.rate_limited"   // 40003
	NotConfigured = "auth.not_configured" // 40004 鉴权未配置，fail-closed 拒绝服务（503，与 401 语义不同）

	// —— 5e4 预算/配额域 ——
	BudgetExceeded = "budget.exceeded" // 50001 任务/租户预算不足

	// —— 6e4 意见治理域 ——
	FindingNotFound  = "finding.not_found" // 60001
	FindingAmbiguous = "finding.ambiguous" // 60002 指纹短码匹配到多条，拒绝猜
	FindingNoMatch   = "finding.no_match"  // 60003 短码无匹配

	// —— 7e4 集成域 ——
	WebhookSignatureBad    = "webhook.signature_invalid" // 70001
	WebhookPayloadTooLarge = "webhook.payload_too_large" // 70002
	PlatformUnreachable    = "platform.unreachable"      // 70003
)

// codes 名字 → 整数。登记表即契约；新码往对应段末尾加。
var codes = map[string]int{
	TaskNotFound: 10001, TaskConflict: 10002, TaskKindUnknown: 10003,
	TaskCoordsInvalid: 10004, TaskNotCancellable: 10005,

	MergeNotEligible: 20001, MergeHeadMismatch: 20002, MergeOpNotFound: 20003,
	MergeOpStateInvalid: 20004, PushHeadMismatch: 20005, PushNotReady: 20006,

	ApprovalRequired: 30001, ApprovalNotFound: 30002, ApprovalDecided: 30003,

	Forbidden: 40001, Unauthorized: 40002, RateLimited: 40003, NotConfigured: 40004,

	BudgetExceeded: 50001,

	FindingNotFound: 60001, FindingAmbiguous: 60002, FindingNoMatch: 60003,

	WebhookSignatureBad: 70001, WebhookPayloadTooLarge: 70002, PlatformUnreachable: 70003,
}

// BizCodeOf 名字 → 整数码（未登记返回 0，调用方应视作编码错误）。
func BizCodeOf(name string) int { return codes[name] }

// NameOf 整数码 → 名字（未知返回空串）。日志/文档侧用。
func NameOf(bizCode int) string {
	for n, c := range codes {
		if c == bizCode {
			return n
		}
	}
	return ""
}

// HTTPStatusOf 错误码 → HTTP 状态码。集中一处，避免各 handler 各拍一个。
// 未登记归 400。
func HTTPStatusOf(name string) int {
	switch name {
	case Unauthorized:
		return 401
	case NotConfigured:
		// 与 401 严格区分：401=你没给凭证；503=服务端压根没配鉴权、拒绝服务。
		return 503
	case Forbidden, ApprovalRequired:
		return 403
	case BudgetExceeded:
		return 402
	case TaskNotFound, MergeOpNotFound, ApprovalNotFound, FindingNotFound, FindingNoMatch:
		return 404
	case TaskConflict, MergeHeadMismatch, PushHeadMismatch, MergeOpStateInvalid,
		ApprovalDecided, FindingAmbiguous:
		return 409
	case RateLimited:
		return 429
	case PlatformUnreachable:
		return 502
	default:
		return 400
	}
}

// New 构造带稳定错误码的 BizError，可直接交给 mw.Fail / mw.FailWithData。
// name 未登记时退化成 500——这属于编码错误，宁可显式炸出来也不要伪装成 400。
func New(name, message string) *oekiterrors.BizError {
	code, ok := codes[name]
	if !ok {
		return &oekiterrors.BizError{BizCode: 500, HTTPCode: 500, Message: "internal: 未登记错误码 " + name}
	}
	return &oekiterrors.BizError{BizCode: code, HTTPCode: HTTPStatusOf(name), Message: message}
}

// NewCause 同 New，附带底层错误供日志展开（不进响应体）。
func NewCause(name, message string, cause error) *oekiterrors.BizError {
	e := New(name, message)
	e.Cause = cause
	return e
}
