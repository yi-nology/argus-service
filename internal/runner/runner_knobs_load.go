// runner_knobs_load.go —— loadTaskKnobs 包级实现（#16 后半批次 4 拆出：
// runner_impl_workflow.go 撞 400 行阈值；转发壳见 runner_knobs.go）。
package runner

import (
	"context"

	"github.com/yi-nology/argus/internal/reportmode"
	"github.com/yi-nology/argus/internal/reporttmpl"
	"github.com/yi-nology/argus/internal/reposettings"
	"github.com/yi-nology/argus/internal/storage"
)

// loadTaskKnobs 的包级实现（转发壳见原文件）。
func loadTaskKnobs(r *Runner, ctx context.Context, task *storage.Task) taskKnobs {
	k := taskKnobs{
		monthlyBudget:      r.Cfg.RepoMonthlyTokenBudget,
		taskTokenBudget:    r.Cfg.EffectiveTaskTokenBudget(),
		maxDiffChars:       r.Cfg.MaxDiffCharsResolved(),
		ocrDelegateEnabled: true, // 缺省跟随部署态；按仓 false 关闭
	}
	// #16 后半批次 4：绑定 ReviewPolicy 层（层级：实例默认 < 绑定 policy@
	// version < repo_settings KV）。先取 policy 值——repo 未设置时以 policy
	// 为 default 生效，repo 显式设置时由下方 Or(policy值) 覆盖（信任分层
	// 红线不动：repo 级热修语义保留）。
	if pk := loadBoundPolicyKnobs(r, ctx, task); pk != nil {
		k.severityFloor = pk.SeverityFloor
		k.findingsCap = pk.FindingsCap
		k.reportMode = pk.ReportMode
		k.reportTemplate = pk.ReportTemplate
		k.advisory = pk.Advisory
		k.minImpactRisk = pk.MinImpactRisk
		k.policyAnchor = pk.Anchor
	}
	row, err := r.Store.GetRepoSetting(ctx, task.Platform, task.Owner, task.Repo)
	if err != nil {
		r.Log.Warn("argus.runner.knobs_load_failed", "task", task.ID, "error", err.Error())
		return k
	}
	if row == nil {
		return k
	}
	rs, err := reposettings.Parse([]byte(row.SettingsJSON))
	if err != nil {
		r.Log.Warn("argus.runner.knobs_corrupt", "task", task.ID, "error", err.Error())
		return k
	}
	k.monthlyBudget = rs.MonthlyTokenBudgetOr(k.monthlyBudget)
	k.taskTokenBudget = rs.TaskTokenBudgetOr(k.taskTokenBudget)
	k.maxDiffChars = rs.MaxDiffCharsOr(k.maxDiffChars)
	// v6.11.0 admin 层模板覆盖：词表复核（reposettings 刻意零依赖不校验词表，
	// 形状外的合法性归消费端）——非法值告警回退空（= 未设置，落下游链）。
	k.commentThrottleMin = rs.CommentThrottleMinutesOr(0)
	k.findingsCap = rs.FindingsCapOr(k.findingsCap)
	k.severityFloor = rs.SeverityFloorOr(k.severityFloor)
	k.ocrDelegateEnabled = rs.OCRDelegateEnabledOr(true)
	k.reportTemplate = rs.ReportTemplateOr(k.reportTemplate)
	// #137 报告模式覆盖：词表复核（形状层不查词表），非法告警回退空落 Resolve 链。
	k.reportMode = rs.ReportModeOr(k.reportMode)
	if k.reportMode != "" && !reportmode.IsValid(k.reportMode) {
		r.Log.Warn("argus.runner.knobs_report_mode_invalid", "task", task.ID,
			"repo", task.Owner+"/"+task.Repo, "value", k.reportMode)
		k.reportMode = ""
	}
	// #215 决策简报 CI 策略：Parse 已校验词表；未设置保持空（消费端落 display）。
	if rs.DecisionCIPolicy != nil {
		k.decisionCIPolicy = rs.DecisionCIPolicyOf()
	}
	// G7 effort 分档：预算倍率在此生效（low×0.5/strict×2）。adaptive 预算侧
	// 恒基准——预算先闸后建（budgetGate 在 prepareContext 之前），diff 体量
	// 此刻不可得；adaptive 的升档（strict 语义）在 buildPluginTask 按 diff
	// 解析后只作用于采样数。effort 仅显式设置时进 taskKnobs（空 = 未设置，
	// 采样数落 manifest 缺省——不与插件声明的 reviewN 抢覆盖）。
	if rs.Effort != nil {
		k.effort = rs.EffortOf()
		if scale := reposettings.EffortBudgetScale(k.effort); scale != 1 {
			k.taskTokenBudget = int(float64(k.taskTokenBudget) * scale)
		}
	}
	// V11 B3 执行模式：Parse 已校验词表；这里取生效值（未设置 = native）。
	k.reviewExecution = rs.ReviewExecutionOf()
	if rs.ReviewHarness != nil {
		k.reviewHarness = *rs.ReviewHarness
	}
	if k.reviewExecution == "delegated" {
		r.Log.Info("argus.runner.delegated_selected", "task", task.ID,
			"repo", task.Owner+"/"+task.Repo, "harness", k.reviewHarness)
	}
	if k.reportTemplate != "" && !reporttmpl.IsValid(k.reportTemplate) {
		r.Log.Warn("argus.runner.knobs_template_invalid", "task", task.ID,
			"repo", task.Owner+"/"+task.Repo, "value", k.reportTemplate)
		k.reportTemplate = ""
	}
	r.Log.Info("argus.runner.knobs_repo_override",
		"task", task.ID, "repo", task.Owner+"/"+task.Repo,
		"monthly_budget", k.monthlyBudget, "task_budget", k.taskTokenBudget,
		"max_diff_chars", k.maxDiffChars, "report_template", k.reportTemplate,
		"decision_ci_policy", k.decisionCIPolicy)
	return k
}
