// runner_failure_classify.go —— 执行失败分类与面向研发的可读排障文案。
package runner

import (
	"strings"

	"github.com/oagentkit/guardx/logredact"
	"github.com/oagentkit/textx/textutil"
)

// classifyUserFailure 将执行错误分类为（是否永久不可重试, 面向研发的脱敏排障摘要）。
// 认证失败、权限不足、仓库/PR 不存在均属永久性故障（NoRetry=true），不再盲目排期刷屏；
// 限流/超时/临时网络抖动保留自动指数退避重试。
func classifyUserFailure(err error) (noRetry bool, userSummary string) {
	if err == nil {
		return false, "审查执行失败"
	}
	redacted := logredact.Redact(err.Error())
	low := strings.ToLower(redacted)
	switch {
	case strings.Contains(low, "401") || strings.Contains(low, "unauthorized") ||
		strings.Contains(low, "bad credentials") || strings.Contains(low, "invalid token"):
		return true, "平台访问令牌无效或已过期，请管理员在「平台账户」更新凭据后重新触发审查"
	case strings.Contains(low, "403") || strings.Contains(low, "forbidden") ||
		strings.Contains(low, "permission denied"):
		return true, "平台访问权限不足（仓库未授权或令牌权限不够），请管理员检查仓库授权后重试"
	case strings.Contains(low, "404") || strings.Contains(low, "not found") ||
		strings.Contains(low, "repo gone"):
		return true, "目标仓库或 PR/MR 不存在（可能已删除、改名或无权访问），任务已终止"
	case strings.Contains(low, "429") || strings.Contains(low, "too many requests") ||
		strings.Contains(low, "rate limit"):
		return false, "上游模型或代码平台触发限流，系统将自动退避重试"
	case strings.Contains(low, "deadline exceeded") || strings.Contains(low, "timeout"):
		return false, "审查执行超时，系统将自动退避重试"
	default:
		return false, textutil.TruncEllipsis(redacted, 240)
	}
}
