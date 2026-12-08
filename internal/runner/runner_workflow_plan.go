// runner_workflow_plan.go —— V13 工作流步骤计划装配：when 条件过滤 → Bot 信任锚
// → 每步 native Selection；条件过滤后剔除悬空 needs/input_from。
package runner

import (
	"context"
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

// workflowStepItem 单个命中步骤（保留配置顺序，summary/计划同序）。
type workflowStepItem struct {
	step requirement.OrchestrationStep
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

// planWorkflowStep 解析单步：when 不命中返回 ok=false；Bot 必须同租户存在、
// 已发布且 native（信任锚与发布口一致）。skipBotTriggers 仅 dry-run 试跑使用。
func (r *Runner) planWorkflowStep(ctx context.Context, st reviewflow.Step, files, labels []string,
	eventType string, env dispatch.SelectionEnv, skipBotTriggers bool) (workflowStepItem, bool, error) {
	if !workflowWhenMatch(st.When, files, labels, eventType) {
		return workflowStepItem{}, false, nil
	}
	rb, err := r.Store.GetReviewBotBySlug(ctx, st.Bot)
	if err != nil {
		return workflowStepItem{}, false, fmt.Errorf("工作流步骤 %q 引用 Bot %q 不可用: %w", st.ID, st.Bot, err)
	}
	version := rb.CurrentVersion
	if st.BotVersion > 0 {
		version = st.BotVersion
	}
	it, err := r.loadReviewBotItem(ctx, rb.ID, version)
	if err != nil {
		return workflowStepItem{}, false, fmt.Errorf("工作流步骤 %q: %w", st.ID, err)
	}
	if it.cfg.EffectiveExecutionMode() != bot.ExecutionNative {
		return workflowStepItem{}, false, fmt.Errorf("工作流步骤 %q 的 Bot %q 是 delegated 模式（V13-a 只接受 native）", st.ID, st.Bot)
	}
	if !skipBotTriggers && !reviewBotTriggerHit(it.cfg.Triggers, files, labels, eventType) {
		return workflowStepItem{}, false, nil // Bot 自身 triggers 未命中：步骤跳过
	}
	spec := dispatch.BotSpec{
		Slug:           it.cfg.Slug,
		Version:        version,
		Instructions:   it.cfg.Instructions,
		GateMode:       it.cfg.EffectiveGateMode(),
		Advisory:       it.cfg.EffectiveGateMode() == bot.GateAdvisory,
		TimeoutSeconds: it.cfg.Execution.EffectiveTimeoutSeconds(),
		MaxReviewN:     it.cfg.Execution.EffectiveMaxReviewN(),
	}
	sel, err := r.Dispatcher.BotSelectionEnv(env, it.cfg.Harness, spec)
	if err != nil {
		return workflowStepItem{}, false, fmt.Errorf("工作流步骤 %q: %w", st.ID, err)
	}
	return workflowStepItem{step: requirement.OrchestrationStep{
		ID: st.ID, BotSlug: it.cfg.Slug, BotVersion: version,
		Mode: st.EffectiveMode(), Needs: st.Needs, InputFrom: st.InputFrom, Selection: sel,
	}}, true, nil
}

// buildWorkflowPlanFromItems 条件过滤后剔除悬空依赖，生成计划与单行摘要。
func buildWorkflowPlanFromItems(wf *storage.ReviewWorkflow, version int,
	cfg *reviewflow.Config, items []workflowStepItem) *reviewBotPlan {
	seen := make(map[string]bool, len(items))
	for _, it := range items {
		seen[it.step.ID] = true
	}
	steps := make([]requirement.OrchestrationStep, 0, len(items))
	parts := make([]string, 0, len(items))
	for _, it := range items {
		it.step.Needs = keepExisting(it.step.Needs, seen)
		it.step.InputFrom = keepExisting(it.step.InputFrom, seen)
		steps = append(steps, it.step)
		parts = append(parts, fmt.Sprintf("%s=%s@v%d/%s", it.step.ID, it.step.BotSlug, it.step.BotVersion, it.step.Mode))
	}
	summary := fmt.Sprintf("workflow:%s@v%d（%d 步：%s）", wf.Slug, version, len(steps), strings.Join(parts, "、"))
	if len(steps) == 0 {
		summary = fmt.Sprintf("workflow:%s@v%d（无步骤命中条件，本次跳过工作流审查）", wf.Slug, version)
	}
	return &reviewBotPlan{
		Artifacts:     map[string]string{},
		Summary:       summary,
		WorkflowSlug:  wf.Slug,
		WorkflowVer:   version,
		MaxParallel:   cfg.Limits.MaxParallel,
		Orchestration: steps,
	}
}

// workflowWhenMatch 工作流步骤条件（类型间 AND、同类型值 OR；全空 = 参与）。
// min_impact_risk 属 V13-c，本批不参与过滤（按参与处理，避免静默跳过）。
func workflowWhenMatch(w reviewflow.When, files, labels []string, eventType string) bool {
	if len(w.Paths) > 0 && !plugin.MatchAnyGlob(w.Paths, files) {
		return false
	}
	if len(w.Labels) > 0 && !plugin.ListOverlap(w.Labels, labels) {
		return false
	}
	if len(w.Events) > 0 && eventType != "" && !slices.Contains(w.Events, eventType) {
		return false
	}
	return true
}

func keepExisting(ids []string, seen map[string]bool) []string {
	if len(ids) == 0 {
		return nil
	}
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		if seen[id] {
			out = append(out, id)
		}
	}
	return out
}
