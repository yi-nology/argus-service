// runner_workflow_plan.go —— V13 工作流步骤计划装配：when 条件过滤 → Bot 信任锚
// → 每步 native Selection；条件过滤后剔除悬空 needs/input_from。
package runner

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/yi-nology/argus/internal/bot"
	"github.com/yi-nology/argus/internal/dispatch"
	"github.com/yi-nology/argus/internal/plugin"
	"github.com/yi-nology/argus/internal/reviewflow"
	"github.com/yi-nology/argus/internal/storage"
	"github.com/yi-nology/argus/internal/workflow/requirement"
)

// planOption 计划解析的可选输入（V13-c：影响面风险）。
type planOption func(*planOptions)

type planOptions struct {
	impactRisk string
}

// withImpactRisk 注入计划期影响面风险（low|medium|high；空 = 未知）。
func withImpactRisk(level string) planOption {
	return func(o *planOptions) {
		o.impactRisk = strings.ToLower(strings.TrimSpace(level))
	}
}

// impactRiskFromArtifacts 从任务 artifacts 的影响面快照提取风险等级。
// 快照缺失/非法/词表外一律返回空（未知）：风险路由按参与处理，避免静默漏审。
func impactRiskFromArtifacts(arts map[string]string) string {
	raw := strings.TrimSpace(arts[plugin.ArtifactImpactView])
	if raw == "" {
		return ""
	}
	var snap struct {
		Risk struct {
			Level string `json:"level"`
		} `json:"risk"`
	}
	if err := json.Unmarshal([]byte(raw), &snap); err != nil {
		return ""
	}
	level := strings.ToLower(strings.TrimSpace(snap.Risk.Level))
	switch level {
	case reviewflow.RiskLow, reviewflow.RiskMedium, reviewflow.RiskHigh:
		return level
	}
	return ""
}

// workflowStepItem 单个命中步骤（保留配置顺序，summary/计划同序）。
type workflowStepItem struct {
	step requirement.OrchestrationStep
	// route V15 风险路由决策（仅多候选步骤；nil = 单 Bot 既有行为）。
	route *workflowStepRoute
}

func workflowFilesLabels(diff *plugin.DiffContext, pr *plugin.PRContext) ([]string, []string) {
	var files []string
	if diff != nil {
		files = make([]string, 0, len(diff.Files))
		for _, f := range diff.Files {
			files = append(files, f.Path)
		}
	}
	return files, pr.Labels
}

// planWorkflowStep 解析单步：when 不命中/Bot triggers 不命中返回显式 skipped
// 节点（保留依赖边）；Bot 必须同租户存在且已发布（信任锚与发布口一致）。
// delegated Bot 作为 Harness 委派步骤参与（V13-c）；skipBotTriggers 仅 dry-run 使用。
func (r *Runner) planWorkflowStep(ctx context.Context, st reviewflow.Step, files, labels []string,
	eventType string, env dispatch.SelectionEnv, skipBotTriggers bool, impactRisk string) (workflowStepItem, error) {
	if !workflowWhenMatch(st.When, files, labels, eventType, impactRisk) {
		return skippedWorkflowItem(st, "when 条件未命中"), nil
	}
	// V15：多候选步骤按历史统计选优（无历史/单候选回落默认 Bot）。
	botSlug, route, err := selectWorkflowBot(r, ctx, st, impactRisk)
	if err != nil {
		return workflowStepItem{}, fmt.Errorf("工作流步骤 %q 风险路由失败: %w", st.ID, err)
	}
	rb, err := r.Store.GetReviewBotBySlug(ctx, botSlug)
	if err != nil {
		return workflowStepItem{}, fmt.Errorf("工作流步骤 %q 引用 Bot %q 不可用: %w", st.ID, botSlug, err)
	}
	version := rb.CurrentVersion
	if st.BotVersion > 0 {
		version = st.BotVersion
	}
	botItem, err := r.loadReviewBotItem(ctx, rb.ID, version)
	if err != nil {
		return workflowStepItem{}, fmt.Errorf("工作流步骤 %q: %w", st.ID, err)
	}
	if !skipBotTriggers && !reviewBotTriggerHit(botItem.cfg.Triggers, files, labels, eventType) {
		skipped := skippedWorkflowItem(st, "Bot 自身 triggers 未命中")
		skipped.step.BotSlug = botItem.cfg.Slug
		skipped.step.BotVersion = version
		skipped.step.Delegated = botItem.cfg.EffectiveExecutionMode() == bot.ExecutionDelegated
		skipped.route = route
		return skipped, nil
	}
	sel, err := r.Dispatcher.BotSelectionEnv(env, botItem.cfg.Harness, reviewBotSpec(botItem))
	if err != nil {
		return workflowStepItem{}, fmt.Errorf("工作流步骤 %q: %w", st.ID, err)
	}
	return workflowStepItem{step: requirement.OrchestrationStep{
		ID: st.ID, BotSlug: botItem.cfg.Slug, BotVersion: version,
		Mode: st.EffectiveMode(), Needs: st.Needs, InputFrom: st.InputFrom, Selection: sel,
		Delegated: botItem.cfg.EffectiveExecutionMode() == bot.ExecutionDelegated,
	}, route: route}, nil
}

// skippedWorkflowItem 条件未命中的显式 skipped 节点（保留 id/依赖/输入声明）。
func skippedWorkflowItem(st reviewflow.Step, reason string) workflowStepItem {
	return workflowStepItem{step: requirement.OrchestrationStep{
		ID: st.ID, BotSlug: strings.TrimSpace(st.Bot),
		Mode: st.EffectiveMode(), Needs: st.Needs, InputFrom: st.InputFrom,
		Skipped: true, SkipReason: reason,
	}}
}

// buildWorkflowPlanFromItems 生成计划与单行摘要。条件未命中的步骤保留为
// skipped 节点、依赖边原样保留——下游不会因为上游被过滤而静默改变语义。
func buildWorkflowPlanFromItems(wf *storage.ReviewWorkflow, version int,
	cfg *reviewflow.Config, items []workflowStepItem) *reviewBotPlan {
	steps := make([]requirement.OrchestrationStep, 0, len(items))
	bots := make([]reviewBotRef, 0, len(items))
	for _, it := range items {
		steps = append(steps, it.step)
		if it.step.BotSlug != "" && it.step.BotVersion > 0 {
			bots = append(bots, reviewBotRef{Slug: it.step.BotSlug, Version: it.step.BotVersion})
		}
	}
	plan := &reviewBotPlan{
		Artifacts:       map[string]string{},
		Summary:         workflowPlanSummary(wf.Slug, version, steps),
		WorkflowSlug:    wf.Slug,
		WorkflowVer:     version,
		WorkflowID:      wf.ID,
		MaxParallel:     cfg.Limits.MaxParallel,
		StepTokenBudget: cfg.Limits.MaxTokensPerStep,
		Orchestration:   steps,
		Bots:            bots,
	}
	attachWorkflowRouteArtifact(plan, items)
	return plan
}

// stepModeLabel 摘要里的步骤模式标签（委派步骤显式标注）。
func stepModeLabel(st requirement.OrchestrationStep) string {
	mode := st.Mode
	if mode == "" {
		mode = "review"
	}
	if st.Delegated {
		return mode + "/delegated"
	}
	return mode
}

// workflowPlanSummary 计划单行摘要（fresh 解析与快照重放共用同一文案）。
func workflowPlanSummary(slug string, version int, steps []requirement.OrchestrationStep) string {
	active := make([]string, 0, len(steps))
	var skipped []string
	for _, st := range steps {
		if st.Skipped {
			reason := strings.TrimSpace(st.SkipReason)
			if reason == "" {
				reason = "条件未命中"
			}
			skipped = append(skipped, fmt.Sprintf("%s(%s)", st.ID, reason))
			continue
		}
		active = append(active, fmt.Sprintf("%s=%s@v%d/%s", st.ID, st.BotSlug, st.BotVersion, stepModeLabel(st)))
	}
	skipNote := ""
	if len(skipped) > 0 {
		skipNote = "；跳过 " + strings.Join(skipped, "、")
	}
	if len(active) == 0 {
		return fmt.Sprintf("workflow:%s@v%d（无步骤命中条件，本次跳过工作流审查%s）",
			slug, version, skipNote)
	}
	return fmt.Sprintf("workflow:%s@v%d（%d 步：%s%s）",
		slug, version, len(active), strings.Join(active, "、"), skipNote)
}

// workflowWhenMatch 工作流步骤条件：同类型值 OR；类型间由 match 控制——
// all（缺省，存量语义）每个已配置类型都要命中；any 任一类型命中即参与。
// min_impact_risk（V13-c）是风险下限门：已知风险低于阈值 → 不参与；风险
// 未知（影响面关闭/构建失败）→ 按参与处理（fail-open，避免静默漏审）。
func workflowWhenMatch(w reviewflow.When, files, labels []string, eventType string, impactRisk ...string) bool {
	if min := strings.TrimSpace(w.MinImpactRisk); min != "" && len(impactRisk) > 0 {
		risk := strings.ToLower(strings.TrimSpace(impactRisk[0]))
		if risk != "" && reviewflow.RiskRank(risk) < reviewflow.RiskRank(min) {
			return false
		}
	}
	if len(w.Paths) == 0 && len(w.Labels) == 0 && len(w.Events) == 0 {
		return true
	}
	pathHit := len(w.Paths) == 0 || plugin.MatchAnyGlob(w.Paths, files)
	labelHit := len(w.Labels) == 0 || plugin.ListOverlap(w.Labels, labels)
	eventHit := len(w.Events) == 0 || eventType == "" || slices.Contains(w.Events, eventType)
	if w.EffectiveMatch() == reviewflow.MatchAny {
		return (len(w.Paths) > 0 && pathHit) ||
			(len(w.Labels) > 0 && labelHit) ||
			(len(w.Events) > 0 && eventHit)
	}
	return pathHit && labelHit && eventHit
}
