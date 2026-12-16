// runner_botspec.go —— Bot 运行参数装配（原 runner_bots.go 拆出：撞 400 行
// 架构阈值；reviewBotSpec 原生/委派/快照重放三处共用，避免口径漂移）。

package runner

import (
	"encoding/json"
	"strings"

	"github.com/yi-nology/argus/internal/bot"
	"github.com/yi-nology/argus/internal/dispatch"
)

// reviewBotSpec Bot 运行参数（原生/委派/快照重放三处共用，避免口径漂移）。
// 引用 HarnessProfile 时执行画像整体以 profile 为准（bot.execution 忽略）。
func reviewBotSpec(it reviewBotItem) dispatch.BotSpec {
	timeout := it.cfg.Execution.EffectiveTimeoutSeconds()
	reviewN := it.cfg.Execution.EffectiveMaxReviewN()
	profileEffort := ""
	if it.profile != nil {
		timeout = it.profile.Execution.EffectiveTimeoutSeconds()
		reviewN = it.profile.Execution.EffectiveMaxReviewN()
		profileEffort = it.profile.Execution.Effort
	}
	return dispatch.BotSpec{
		Slug:           it.cfg.Slug,
		Version:        it.version,
		Instructions:   it.cfg.Instructions,
		GateMode:       it.cfg.EffectiveGateMode(),
		Advisory:       it.cfg.EffectiveGateMode() == bot.GateAdvisory,
		TimeoutSeconds: timeout,
		MaxReviewN:     reviewN,
		// 专岗引擎参数（OCR B2/B3）：config_json 随 bot 版本冻结；画像 effort
		// 非空时覆盖（「执行画像以 profile 为准」与 timeout/max_review_n 同语义）。
		EngineParamsJSON: engineParamsJSON(it.cfg.EngineParams, profileEffort),
	}
}

// engineParamsJSON 专岗引擎参数序列化（全空返回空串 = 不注入）。
func engineParamsJSON(p *bot.EngineParams, profileEffort string) string {
	if p == nil && profileEffort == "" {
		return ""
	}
	merged := bot.EngineParams{}
	if p != nil {
		merged = *p
	}
	if e := strings.TrimSpace(profileEffort); e != "" {
		merged.Effort = e
	}
	raw, err := json.Marshal(merged)
	if err != nil || string(raw) == "{}" {
		return ""
	}
	return string(raw)
}
