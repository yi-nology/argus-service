package requirement

import (
	"context"
	"errors"
	"testing"

	"github.com/yi-nology/argus/internal/plugin"
)

// TestIsRetryablePluginFailure 受限补审只重试可能瞬时恢复的失败；超时类失败
// 重试会再等一个完整插件超时（线上 ocr 单次 1800s）、配置/鉴权类错误重试
// 无法自愈——都应跳过，避免放大耗时与 token 成本。
func TestIsRetryablePluginFailure(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, false},
		{"canceled", context.Canceled, false},
		{"deadline", context.DeadlineExceeded, false},
		{"typed timeout", plugin.NewExecutionError(plugin.StatusTimeout, errors.New("x")), false},
		{"string timeout", errors.New("llm: call failed: context deadline exceeded"), false},
		{"config api key", errors.New("all file review(s) failed — check your LLM configuration and API key"), false},
		{"401", errors.New("POST /api: 401 Bad credentials"), false},
		{"model not found", errors.New("openai: model not found: qwen-x"), false},
		{"connection reset", errors.New("read tcp: connection reset by peer"), true},
		{"429", errors.New("429 Too Many Requests"), true},
		{"plugin panic", errors.New("插件 panic: runtime error"), true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isRetryablePluginFailure(tc.err); got != tc.want {
				t.Fatalf("isRetryablePluginFailure(%v)=%v want %v", tc.err, got, tc.want)
			}
		})
	}
}

func TestRetrySkipReason(t *testing.T) {
	if got := retrySkipReason(plugin.NewExecutionError(plugin.StatusTimeout, errors.New("x"))); got == "" {
		t.Fatal("超时类失败应有跳过原因")
	}
	if got := retrySkipReason(errors.New("401 Bad credentials")); got == "" {
		t.Fatal("配置/鉴权类失败应有跳过原因")
	}
}
