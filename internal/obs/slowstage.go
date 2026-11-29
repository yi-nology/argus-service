// slowstage.go —— 慢阶段采样（D5）。
//
// 阶段耗时此前只进 Prometheus 直方图：性能回归能从指标上看见「变慢了」，
// 但定位「哪个任务的哪个阶段、卡在哪个模型」只能去翻全量日志。这里给一条
// 明确的慢路径留痕——超过阈值才打，结构化字段齐全（task/stage/耗时），
// 不淹没常规日志。
//
// 取舍：
//   - 阈值可配（ARGUS_SLOW_STAGE_THRESHOLD，秒，缺省 60），0 = 关闭；
//   - 只加日志不加指标——指标已由 argus_stage_duration_seconds 覆盖，
//     重复记账会让「变慢了」和「慢在哪」两件事搅在一起；
//   - hook 形态与 plugin.Hook* 一致（obs 装配期注入），业务层零依赖反转。

package obs

import (
	"context"
	"os"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/oekit/logx"
)

// slowStageLogger 装配期注入；未注入时慢采样静默旁路（不影响主流程）。
var slowStageLogger atomic.Pointer[logx.Logger]

// slowStageThresholdNs 阈值（纳秒）；0 = 关闭。
var slowStageThresholdNs atomic.Int64

// InitSlowStage 启用慢阶段采样。threshold 传 0 表示读 ARGUS_SLOW_STAGE_THRESHOLD
// （缺省 60 秒）；显式传负数表示关闭。
func InitSlowStage(log logx.Logger, threshold time.Duration) {
	if threshold == 0 {
		threshold = slowStageThresholdFromEnv()
	}
	if threshold <= 0 {
		// 显式关闭：必须清掉旧阈值与 logger。早退不清理会让「已开启的采样
		// 永远关不掉」——那是个静默的排障噪音源。
		slowStageThresholdNs.Store(0)
		slowStageLogger.Store(nil)
		return
	}
	slowStageLogger.Store(&log)
	slowStageThresholdNs.Store(int64(threshold))
	log.Info("argus.slow_stage.enabled", "threshold", threshold.String())
}

func slowStageThresholdFromEnv() time.Duration {
	v := os.Getenv("ARGUS_SLOW_STAGE_THRESHOLD")
	if v == "" {
		return 60 * time.Second
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return 60 * time.Second // 非法值回落默认，不炸
	}
	if n < 0 {
		return 0 // 负数 = 显式关闭（与 InitSlowStage 的语义一致）
	}
	return time.Duration(n) * time.Second
}

// SlowStageThreshold 当前生效阈值（0=关闭）；供测试与 /version 自述。
func SlowStageThreshold() time.Duration {
	return time.Duration(slowStageThresholdNs.Load())
}

// NotifySlowStage 由 plugin.ReportStageDuration 调用：超阈值才留痕。
// taskID 从调用方上下文取（没有就留空）——慢日志的价值就在「是哪个任务」。
func NotifySlowStage(ctx context.Context, taskID, stage string, d time.Duration) {
	if d <= 0 {
		return
	}
	th := SlowStageThreshold()
	if th <= 0 || d < th {
		return
	}
	logp := slowStageLogger.Load()
	if logp == nil {
		return
	}
	// 慢阶段是排障线索不是错误：用 Warn 让它在常规日志里可捞，又不触发告警噪音。
	(*logp).Warn("argus.stage.slow",
		"task_id", taskID, "stage", stage,
		"duration", d.String(), "duration_ms", d.Milliseconds(),
		"threshold", th.String())
}
