package requirement

import (
	"context"
	"errors"
	"strings"

	"github.com/oagentkit/llm"

	"github.com/yi-nology/argus/internal/plugin"
)

// retryPolicy —— G4 受限补审的失败分类（真实数据校准）。
// 线上插件失败以超时为主（ocr 单次 timeout 1800s、schema-consistency 900s），
// 盲目重试只会再等一轮完整超时并放大 token 成本；配置/鉴权错误重试也无法
// 自愈。仅对可能瞬时恢复的失败（连接重置、429、输出解析失败、panic 等）
// 执行受限补审。

// isRetryablePluginFailure 失败是否值得补审重试。
func isRetryablePluginFailure(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	if plugin.StatusFromError(err) == plugin.StatusTimeout {
		return false
	}
	s := strings.ToLower(err.Error())
	for _, marker := range []string{
		"deadline exceeded", "timeout", "timed out",
		"401 ", "403 ", "unauthorized", "forbidden",
		"api key", "llm configuration", "model not found",
	} {
		if strings.Contains(s, marker) {
			return false
		}
	}
	return true
}

// retrySkipReason 跳过重试的可读原因（进受降注记）。
func retrySkipReason(err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, context.DeadlineExceeded) || plugin.StatusFromError(err) == plugin.StatusTimeout {
		return "超时类失败，重试可能再次长耗时"
	}
	s := strings.ToLower(err.Error())
	for _, marker := range []string{"deadline exceeded", "timeout", "timed out"} {
		if strings.Contains(s, marker) {
			return "超时类失败，重试可能再次长耗时"
		}
	}
	return "疑似配置/鉴权错误，重试无法自愈"
}

// retryBudgetOK 受限补审预算余量门：nil/limit<=0（无界）允许；剩余 <=0 拒绝；
// 剩余不足总额 10% 也拒绝——避免把最后零头预算交给可能再消耗数十万 token 的
// 重型插件重试。返回 (是否允许, 拒绝原因)。
func retryBudgetOK(budget *llm.Budget) (bool, string) {
	if budget == nil {
		return true, ""
	}
	limit := budget.Limit()
	if limit <= 0 {
		return true, "" // 无界预算
	}
	rem := budget.Remaining()
	if rem <= 0 {
		return false, "任务 token 预算已耗尽"
	}
	if rem < limit/10 {
		return false, "剩余 token 预算不足 10%，避免重试放大成本"
	}
	return true, ""
}
