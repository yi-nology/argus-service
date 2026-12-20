// runner_failure_classify.go —— 执行失败分类与面向研发的可读排障文案。
package runner

import (
	"errors"
	"strings"

	"github.com/oagentkit/guardx/logredact"
	"github.com/oagentkit/textx/textutil"
	"github.com/yi-nology/go-git-platform/provider"

	"github.com/yi-nology/argus/internal/argusctx"
)

// ErrDraftSkipped 目标为 draft PR 且 ARGUS_SKIP_DRAFT 生效（#138）：三条任务源
// （poller/webhook/API）对 draft 同判据收口的 runner 侧权威守卫——落终态注明
// 原因但零外部写（不回帖、不建 marker），与「草稿不审」产品语义一致。
var ErrDraftSkipped = errors.New("draft PR 不受理（ARGUS_SKIP_DRAFT=true）——请将 PR 标记为 Ready for review 后重新触发审查")

const (
	failMsgGeneric   = "审查执行失败"
	failMsgAuth      = "平台访问令牌无效或已过期，请管理员在「平台账户」更新凭据后重新触发审查"
	failMsgForbidden = "平台访问权限不足（仓库未授权或令牌权限不够），请管理员检查仓库授权后重试"
	failMsgNotFound  = "目标仓库或 PR/MR 不存在（可能已删除、改名或无权访问），任务已终止"
	failMsgRepoMoved = "目标仓库已在平台改名或迁移（旧路径写操作被拒），请更新仓库坐标配置后重试"
	failMsgRateLimit = "上游模型或代码平台触发限流，系统将自动退避重试"
	failMsgTimeout   = "审查执行超时，系统将自动退避重试"
)

func classifyTypedProviderError(err error) (noRetry bool, msg string, matched bool) {
	switch {
	case provider.IsRateLimited(err):
		return false, failMsgRateLimit, true
	case provider.IsAuthentication(err):
		return true, failMsgAuth, true
	case provider.IsForbidden(err):
		return true, failMsgForbidden, true
	case provider.IsNotFound(err):
		return true, failMsgNotFound, true
	case argusctx.IsRepoMoved(err):
		return true, failMsgRepoMoved, true
	default:
		return false, "", false
	}
}

func containsAny(s string, needles ...string) bool {
	for _, n := range needles {
		if strings.Contains(s, n) {
			return true
		}
	}
	return false
}

func classifyFailureText(low string) (noRetry bool, msg string, matched bool) {
	switch {
	case containsAny(low, "401 unauthorized", "status 401", "http 401", "unauthorized", "bad credentials", "invalid token"):
		return true, failMsgAuth, true
	case containsAny(low, "403 forbidden", "status 403", "http 403", "forbidden", "permission denied"):
		return true, failMsgForbidden, true
	case containsAny(low, "404 not found", "status 404", "http 404", "404:", "repo gone"):
		return true, failMsgNotFound, true
	case containsAny(low, "moved project", "moved permanently"):
		return true, failMsgRepoMoved, true
	case containsAny(low, "429 too many requests", "status 429", "http 429", "too many requests", "rate limit"):
		return false, failMsgRateLimit, true
	case containsAny(low, "deadline exceeded", "timeout"):
		return false, failMsgTimeout, true
	default:
		return false, "", false
	}
}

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
		return false, failMsgGeneric
	}
	if errors.Is(err, ErrDraftSkipped) {
		return true, ErrDraftSkipped.Error()
	}
	if noRetry, msg, ok := classifyTypedProviderError(err); ok {
		return noRetry, msg
	}
	redacted := logredact.Redact(err.Error())
	if noRetry, msg, ok := classifyFailureText(strings.ToLower(redacted)); ok {
		return noRetry, msg
	}
	return false, textutil.TruncEllipsis(redacted, 240)
}
