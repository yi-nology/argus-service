// service_reposettings_effective.go —— 按仓配置生效值计算（详情/列表共用单源）。

package service

import (
	"github.com/yi-nology/argus/internal/config"
	"github.com/yi-nology/argus/internal/reportmode"
	"github.com/yi-nology/argus/internal/reporttmpl"
	"github.com/yi-nology/argus/internal/reposettings"
)

// resolveRepoSettingsEffective 按全局默认 + 按仓覆盖直接产出 effective 读面（单 map）。
func resolveRepoSettingsEffective(cfg *config.Config, rs *reposettings.Settings) map[string]any {
	if cfg == nil {
		cfg = &config.Config{}
	}
	eff := map[string]any{
		"monthly_token_budget":     rs.MonthlyTokenBudgetOr(cfg.RepoMonthlyTokenBudget),
		"task_token_budget":        rs.TaskTokenBudgetOr(cfg.EffectiveTaskTokenBudget()),
		"max_diff_chars":           rs.MaxDiffCharsOr(cfg.MaxDiffCharsResolved()),
		"findings_cap":             rs.FindingsCapOr(0),
		"comment_throttle_minutes": rs.CommentThrottleMinutesOr(0),
		// 裁决链与 runner 消费同判据（reportmode.Resolve / reporttmpl.Resolve：repo > env > 缺省）。
		"report_mode":        reportmode.Resolve(rs.ReportModeOr(""), cfg.ReportMode),
		"report_template":    reporttmpl.Resolve(rs.ReportTemplateOr(""), cfg.ReportTemplate),
		"severity_floor":     rs.SeverityFloorOr(""),
		"decision_ci_policy": rs.DecisionCIPolicyOf(),
	}
	return eff
}
