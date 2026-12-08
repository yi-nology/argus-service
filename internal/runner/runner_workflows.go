// runner_workflows.go —— V13-a 仓库绑定的 Review Workflow 解析：工作流发布快照
// → 步骤条件过滤（when + Bot triggers）→ 显式 OrchestrationStep 计划。
//
// 与 V12 Bot 绑定互斥（fail-closed）：同仓同时存在两类绑定 → 任务失败，避免
// 两套选择面静默覆盖。无 workflow 绑定完全回退 V12 路径。
package runner

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/yi-nology/argus/internal/bot"
	"github.com/yi-nology/argus/internal/dispatch"
	"github.com/yi-nology/argus/internal/plugin"
	"github.com/yi-nology/argus/internal/reviewflow"
	"github.com/yi-nology/argus/internal/storage"
	"github.com/yi-nology/argus/internal/workflow/requirement"
)

// resolveReviewWorkflow 解析工作流绑定；handled=false 表示无绑定（走 V12 路径）。
func (r *Runner) resolveReviewWorkflow(ctx context.Context, task *storage.Task, pr *plugin.PRContext,
	diff *plugin.DiffContext, knobs taskKnobs) (taskKnobs, *reviewBotPlan, bool, error) {
	// dry-run Bot 显式覆盖优先（试跑指定 Bot，不读仓库工作流绑定）。
	if task != nil && strings.TrimSpace(storage.DecodeJSONMap(task.ArtifactsJSON)[plugin.ArtifactBotOverride]) != "" {
		return knobs, nil, false, nil
	}
	bindings, err := r.Store.ListReviewWorkflowBindingsForRepo(ctx, pr.Platform, pr.Owner, pr.Repo)
	if err != nil {
		return knobs, nil, true, fmt.Errorf("读取工作流绑定失败: %w", err)
	}
	if len(bindings) == 0 {
		return knobs, nil, false, nil
	}
	if len(bindings) > 1 {
		return knobs, nil, true, fmt.Errorf("同一仓库绑定了 %d 个 Review Workflow（最多 1 个）", len(bindings))
	}
	// 与 Bot 绑定互斥（运行期再 fail-closed 一次；service 绑定口已拦截）。
	if bots, err := r.Store.ListReviewBotBindingsForRepo(ctx, pr.Platform, pr.Owner, pr.Repo); err != nil {
		return knobs, nil, true, fmt.Errorf("读取 Bot 绑定失败: %w", err)
	} else if len(bots) > 0 {
		return knobs, nil, true, fmt.Errorf("仓库同时绑定了 Review Bot 与 Review Workflow（互斥，请先解绑一类）")
	}
	wf, err := r.Store.GetReviewWorkflow(ctx, bindings[0].WorkflowID)
	if err != nil {
		return knobs, nil, true, fmt.Errorf("工作流不可用: %w", err)
	}
	if wf.Status != bot.StatusPublished || wf.CurrentVersion == 0 {
		return knobs, nil, true, fmt.Errorf("工作流 %q 未发布（status=%s）", wf.Slug, wf.Status)
	}
	snap, err := r.Store.GetReviewWorkflowVersion(ctx, wf.ID, wf.CurrentVersion)
	if err != nil {
		return knobs, nil, true, fmt.Errorf("读取工作流 %q v%d 快照失败: %w", wf.Slug, wf.CurrentVersion, err)
	}
	cfg, err := reviewflow.ParseConfig([]byte(snap.ConfigJSON))
	if err != nil {
		return knobs, nil, true, fmt.Errorf("工作流 %q 配置非法: %w", wf.Slug, err)
	}
	cfg.Normalize()
	if err := cfg.Validate(); err != nil {
		return knobs, nil, true, fmt.Errorf("工作流 %q 配置校验失败: %w", wf.Slug, err)
	}

	env := r.Dispatcher.NewSelectionEnv(ctx)
	var files, labels []string
	if diff != nil {
		files = make([]string, 0, len(diff.Files))
		for _, f := range diff.Files {
			files = append(files, f.Path)
		}
	}
	labels = pr.Labels

	type included struct {
		step requirement.OrchestrationStep
	}
	items := make([]included, 0, len(cfg.Steps))
	for i := range cfg.Steps {
		st := cfg.Steps[i]
		if !workflowWhenMatch(st.When, files, labels, pr.EventType) {
			continue
		}
		rb, err := r.Store.GetReviewBotBySlug(ctx, st.Bot)
		if err != nil {
			return knobs, nil, true, fmt.Errorf("工作流步骤 %q 引用 Bot %q 不可用: %w", st.ID, st.Bot, err)
		}
		version := rb.CurrentVersion
		if st.BotVersion > 0 {
			version = st.BotVersion
		}
		it, err := r.loadReviewBotItem(ctx, rb.ID, version)
		if err != nil {
			return knobs, nil, true, fmt.Errorf("工作流步骤 %q: %w", st.ID, err)
		}
		if it.cfg.EffectiveExecutionMode() != bot.ExecutionNative {
			return knobs, nil, true, fmt.Errorf("工作流步骤 %q 的 Bot %q 是 delegated 模式（V13-a 只接受 native）", st.ID, st.Bot)
		}
		if !reviewBotTriggerHit(it.cfg.Triggers, files, labels, pr.EventType) {
			continue // Bot 自身 triggers 未命中：步骤跳过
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
			return knobs, nil, true, fmt.Errorf("工作流步骤 %q: %w", st.ID, err)
		}
		items = append(items, included{step: requirement.OrchestrationStep{
			ID: st.ID, BotSlug: it.cfg.Slug, BotVersion: version,
			Mode: st.EffectiveMode(), Needs: st.Needs, InputFrom: st.InputFrom, Selection: sel,
		}})
	}

	// 条件过滤后剔除指向已排除步骤的依赖/输入（DAG 保持无环可执行）。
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
	summary := fmt.Sprintf("workflow:%s@v%d（%d 步：%s）", wf.Slug, wf.CurrentVersion, len(steps), strings.Join(parts, "、"))
	if len(steps) == 0 {
		summary = fmt.Sprintf("workflow:%s@v%d（无步骤命中条件，本次跳过工作流审查）", wf.Slug, wf.CurrentVersion)
	}
	knobs.reviewExecution = "native"
	knobs.reviewHarness = ""
	plan := &reviewBotPlan{
		Artifacts:     map[string]string{},
		Summary:       summary,
		WorkflowSlug:  wf.Slug,
		WorkflowVer:   wf.CurrentVersion,
		MaxParallel:   cfg.Limits.MaxParallel,
		Orchestration: steps,
	}
	plan.Artifacts[plugin.ArtifactWorkflowSummary] = summary
	plan.Artifacts[plugin.ArtifactWorkflowSlug] = wf.Slug
	plan.Artifacts[plugin.ArtifactWorkflowVersion] = strconv.Itoa(wf.CurrentVersion)
	return knobs, plan, true, nil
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
