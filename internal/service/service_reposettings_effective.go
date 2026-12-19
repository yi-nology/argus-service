// service_reposettings_effective.go —— 按仓配置生效值计算（详情/列表共用单源）。

package service

import (
	"github.com/yi-nology/argus/internal/config"
	"github.com/yi-nology/argus/internal/reportmode"
	"github.com/yi-nology/argus/internal/reporttmpl"
	"github.com/yi-nology/argus/internal/reposettings"
)

// repoSettingsGlobalEffective 全局默认层（未命中按仓覆盖时的生效基线）。
func repoSettingsGlobalEffective(s *Service) (map[string]int, map[string]string) {
	cfg := s.Cfg
	if cfg == nil {
		cfg = &config.Config{}
	}
	effNum := map[string]int{
		"monthly_token_budget":     cfg.RepoMonthlyTokenBudget,
		"task_token_budget":        cfg.EffectiveTaskTokenBudget(),
		"max_diff_chars":           cfg.MaxDiffCharsResolved(),
		"findings_cap":             0,
		"comment_throttle_minutes": 0,
	}
	// report_mode 生效值透出（#137 易用性）：配置了不知道生效是什么等于没配。
	// 裁决链与 runner 消费同判据（reportmode.Resolve：repo > env > detailed）。
	effStr := map[string]string{
		"report_mode":        reportmode.Resolve("", cfg.ReportMode),
		"report_template":    reporttmpl.Resolve("", cfg.ReportTemplate),
		"severity_floor":     "",
		"decision_ci_policy": reposettings.DecisionCIPolicyDefault,
	}
	return effNum, effStr
}

// applyRepoSettingsEffective 把按仓覆盖叠加到全局默认（空字段继承全局）。
func applyRepoSettingsEffective(s *Service, effNum map[string]int, effStr map[string]string, rs *reposettings.Settings) {
	if rs == nil {
		return
	}
	cfg := s.Cfg
	if cfg == nil {
		cfg = &config.Config{}
	}
	effNum["monthly_token_budget"] = rs.MonthlyTokenBudgetOr(effNum["monthly_token_budget"])
	effNum["task_token_budget"] = rs.TaskTokenBudgetOr(effNum["task_token_budget"])
	effNum["max_diff_chars"] = rs.MaxDiffCharsOr(effNum["max_diff_chars"])
	effNum["findings_cap"] = rs.FindingsCapOr(0)
	effNum["comment_throttle_minutes"] = rs.CommentThrottleMinutesOr(0)
	effStr["report_mode"] = reportmode.Resolve(rs.ReportModeOr(""), cfg.ReportMode)
	effStr["report_template"] = reporttmpl.Resolve(rs.ReportTemplateOr(""), cfg.ReportTemplate)
	effStr["severity_floor"] = rs.SeverityFloorOr("")
	effStr["decision_ci_policy"] = rs.DecisionCIPolicyOf()
}

// flattenRepoEffective 数值+字符串旋钮统一装入 effective map（契约单一读面）。
func flattenRepoEffective(effNum map[string]int, effStr map[string]string) map[string]any {
	eff := make(map[string]any, len(effNum)+len(effStr))
	for k, v := range effNum {
		eff[k] = v
	}
	for k, v := range effStr {
		eff[k] = v
	}
	return eff
}
