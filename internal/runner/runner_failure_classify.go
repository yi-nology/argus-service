// runner_failure_classify.go —— 执行失败分类与面向研发的可读排障文案。
package runner

import (
	"errors"
	"strings"

	"github.com/oagentkit/guardx/logredact"
	"github.com/oagentkit/textx/textutil"
	"github.com/yi-nology/go-git-platform/provider"
)

// ErrDraftSkipped 目标为 draft PR 且 ARGUS_SKIP_DRAFT 生效（#138）：三条任务源
// （poller/webhook/API）对 draft 同判据收口的 runner 侧权威守卫——落终态注明
// 原因但零外部写（不回帖、不建 marker），与「草稿不审」产品语义一致。
var ErrDraftSkipped = errors.New("draft PR 不受理（ARGUS_SKIP_DRAFT=true）——请将 PR 标记为 Ready for review 后重新触发审查")

// classifyUserFailure 将执行错误分类为（是否永久不可重试, 面向研发的脱敏排障摘要）。
// 认证失败、权限不足、仓库/PR 不存在均属永久性故障（NoRetry=true），不再盲目排期刷屏；
// 限流/超时/临时网络抖动保留自动指数退避重试。
//
// 判据顺序（2026-12-05 审计修正）：**先走 SDK 类型化哨兵**，再回退窄形态文本。
// 旧实现对整条错误串找 "404"/"not found"，LLM 的 "model not found"、插件的
// "command not found" 会被误判成「PR 不存在」并永久 NoRetry；裸数字 "404" 也会
// 命中正文里的 PR 号。文本回退只认 HTTP 状态短语（"404 not found"/"status 404"/
// "http 404"），不再做裸 "not found" 子串匹配。
func classifyUserFailure(err error) (noRetry bool, userSummary string) {
	if err == nil {
		return false, "审查执行失败"
	}
	if errors.Is(err, ErrDraftSkipped) {
		return true, ErrDraftSkipped.Error()
	}
	// 类型化判据（平台 SDK 的哨兵；不依赖错误文案）。
	switch {
	case provider.IsRateLimited(err):
		return false, "上游模型或代码平台触发限流，系统将自动退避重试"
	case provider.IsAuthentication(err):
		return true, "平台访问令牌无效或已过期，请管理员在「平台账户」更新凭据后重新触发审查"
	case provider.IsForbidden(err):
		return true, "平台访问权限不足（仓库未授权或令牌权限不够），请管理员检查仓库授权后重试"
	case provider.IsNotFound(err):
		return true, "目标仓库或 PR/MR 不存在（可能已删除、改名或无权访问），任务已终止"
	}
	redacted := logredact.Redact(err.Error())
	low := strings.ToLower(redacted)
	switch {
	case strings.Contains(low, "401 unauthorized") || strings.Contains(low, "status 401") ||
		strings.Contains(low, "http 401") || strings.Contains(low, "unauthorized") ||
		strings.Contains(low, "bad credentials") || strings.Contains(low, "invalid token"):
		return true, "平台访问令牌无效或已过期，请管理员在「平台账户」更新凭据后重新触发审查"
	case strings.Contains(low, "403 forbidden") || strings.Contains(low, "status 403") ||
		strings.Contains(low, "http 403") || strings.Contains(low, "forbidden") ||
		strings.Contains(low, "permission denied"):
		return true, "平台访问权限不足（仓库未授权或令牌权限不够），请管理员检查仓库授权后重试"
	case strings.Contains(low, "404 not found") || strings.Contains(low, "status 404") ||
		strings.Contains(low, "http 404") || strings.Contains(low, "404:") ||
		strings.Contains(low, "repo gone"):
		return true, "目标仓库或 PR/MR 不存在（可能已删除、改名或无权访问），任务已终止"
	case strings.Contains(low, "429 too many requests") || strings.Contains(low, "status 429") ||
		strings.Contains(low, "http 429") || strings.Contains(low, "too many requests") ||
		strings.Contains(low, "rate limit"):
		return false, "上游模型或代码平台触发限流，系统将自动退避重试"
	case strings.Contains(low, "deadline exceeded") || strings.Contains(low, "timeout"):
		return false, "审查执行超时，系统将自动退避重试"
	default:
		return false, textutil.TruncEllipsis(redacted, 240)
	}
}
