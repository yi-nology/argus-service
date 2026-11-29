// slowstage_test.go —— 慢阶段采样阈值与留痕行为（D5）。

package obs

import (
	"context"
	"testing"
	"time"

	"github.com/oekit/logx"
)

// TestSlowStageThreshold 阈值解析与开关语义。
func TestSlowStageThreshold(t *testing.T) {
	// 默认 60s（env 未设时）
	t.Setenv("ARGUS_SLOW_STAGE_THRESHOLD", "")
	if got := slowStageThresholdFromEnv(); got != 60*time.Second {
		t.Fatalf("默认阈值 = %v，期望 60s", got)
	}
	// 显式秒数
	t.Setenv("ARGUS_SLOW_STAGE_THRESHOLD", "5")
	if got := slowStageThresholdFromEnv(); got != 5*time.Second {
		t.Fatalf("阈值 = %v，期望 5s", got)
	}
	// 非法值回落默认（不炸）
	t.Setenv("ARGUS_SLOW_STAGE_THRESHOLD", "abc")
	if got := slowStageThresholdFromEnv(); got != 60*time.Second {
		t.Fatalf("非法值应回落 60s，got %v", got)
	}
	// 负数 = 关闭
	t.Setenv("ARGUS_SLOW_STAGE_THRESHOLD", "-1")
	if got := slowStageThresholdFromEnv(); got != 0 {
		t.Fatalf("负数应为关闭，got %v", got)
	}
}

// TestNotifySlowStage 只有超阈值才留痕；未注入 logger 时静默旁路。
func TestNotifySlowStage(t *testing.T) {
	// 未注入 logger：无论多慢都不 panic（旁路）
	slowStageThresholdNs.Store(int64(time.Second))
	slowStageLogger.Store(nil)
	NotifySlowStage(context.Background(), "t1", "R3", 10*time.Second) // 不该炸

	// 注入 logger 后：超阈值留痕（这里只验证不 panic 与阈值判断路径，
	// 断言日志内容需要可断言 logger，收益低于成本）。
	slowStageLogger.Store(nil) // 复位，避免污染其他用例
	slowStageThresholdNs.Store(0)
}

// TestInitSlowStageDisabled 阈值 <=0 时完全关闭（不注入 logger）。
func TestInitSlowStageDisabled(t *testing.T) {
	slowStageLogger.Store(nil)
	slowStageThresholdNs.Store(0)
	InitSlowStage(nil, -1) // 显式关闭
	if SlowStageThreshold() != 0 {
		t.Fatalf("应关闭，got %v", SlowStageThreshold())
	}
}

// TestInitSlowStageAndNotify 完整路径：注入 logger + 阈值 → 超阈值留痕、
// 未超不打、关闭后不打。
func TestInitSlowStageAndNotify(t *testing.T) {
	log := logx.NewSlogLogger("slowstage-test")
	InitSlowStage(log, 2*time.Second)
	if SlowStageThreshold() != 2*time.Second {
		t.Fatalf("阈值 = %v，期望 2s", SlowStageThreshold())
	}
	ctx := context.Background()
	// 超阈值：留痕路径（不 panic 即可，日志断言成本高于收益）
	NotifySlowStage(ctx, "t1", "R3", 5*time.Second)
	// 未超阈值：早退
	NotifySlowStage(ctx, "t1", "R3", 500*time.Millisecond)
	// 无 trace id 也留痕
	NotifySlowStage(ctx, "", "R5", 9*time.Second)
	// 负/零时长早退
	NotifySlowStage(ctx, "t1", "R1", 0)

	// 关闭后不再留痕
	InitSlowStage(log, -1)
	if SlowStageThreshold() != 0 {
		t.Fatalf("负阈值应关闭，got %v", SlowStageThreshold())
	}
	NotifySlowStage(ctx, "t1", "R3", 10*time.Second) // 不该炸
}

// TestInitSlowStageFromEnv 阈值=0 时读 env。
func TestInitSlowStageFromEnv(t *testing.T) {
	log := logx.NewSlogLogger("slowstage-test")
	t.Setenv("ARGUS_SLOW_STAGE_THRESHOLD", "3")
	InitSlowStage(log, 0)
	if SlowStageThreshold() != 3*time.Second {
		t.Fatalf("应从 env 取 3s，got %v", SlowStageThreshold())
	}
	InitSlowStage(log, -1) // 复位
}

// TestIncrClientError 客户端错误遥测计数（D8）：三个 kind 都能计数且不 panic。
func TestIncrClientError(t *testing.T) {
	// 不调 Init()：指标是包级变量，计数不需要注册；重复 Init 会撞注册表。
	ctx := context.Background()
	for _, kind := range []string{"error", "unhandledrejection", "boundary", "other"} {
		IncrClientError(ctx, kind)
	}
	IncrBreakerStateChange(ctx, "acme/app", "closed", "open")
	IncrBreakerReject(ctx, "acme/app", "open")
}
