// runner_botspec.go —— Bot 运行参数装配（原 runner_bots.go 拆出：撞 400 行
// 架构阈值；reviewBotSpec 原生/委派/快照重放三处共用，避免口径漂移）。

package runner

import (
	"encoding/json"

	"github.com/yi-nology/argus/internal/bot"
	"github.com/yi-nology/argus/internal/dispatch"
)

// reviewBotSpec Bot 运行参数（原生/委派/快照重放三处共用，避免口径漂移）。
// 引用 HarnessProfile 时执行画像整体以 profile 为准（bot.execution 忽略）。
func reviewBotSpec(it reviewBotItem) dispatch.BotSpec {
	timeout := it.cfg.Execution.EffectiveTimeoutSeconds()
	reviewN := it.cfg.Execution.EffectiveMaxReviewN()
	if it.profile != nil {
		timeout = it.profile.Execution.EffectiveTimeoutSeconds()
		reviewN = it.profile.Execution.EffectiveMaxReviewN()
	}
	return dispatch.BotSpec{
		Slug:           it.cfg.Slug,
		Version:        it.version,
		Instructions:   it.cfg.Instructions,
		GateMode:       it.cfg.EffectiveGateMode(),
		Advisory:       it.cfg.EffectiveGateMode() == bot.GateAdvisory,
		TimeoutSeconds: timeout,
		MaxReviewN:     reviewN,
		// 专岗引擎参数（OCR B2）：config_json 已随 bot 版本冻结，序列化即传。
		EngineParamsJSON: engineParamsJSON(it.cfg.EngineParams),
	}
}

// engineParamsJSON 专岗引擎参数序列化（nil/空对象返回空串 = 不注入）。
func engineParamsJSON(p *bot.EngineParams) string {
	if p == nil {
		return ""
	}
	raw, err := json.Marshal(p)
	if err != nil || string(raw) == "{}" {
		return ""
	}
	return string(raw)
}
