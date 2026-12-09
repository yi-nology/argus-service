// runner_workflows.go —— V13 Review Workflow 解析：dry-run 显式覆盖 > 仓库绑定；
// 工作流发布快照 → 步骤条件过滤（when + Bot triggers）→ 显式 OrchestrationStep 计划。
//
// 与 V12 Bot 绑定互斥（fail-closed）：同仓同时存在两类绑定 → 任务失败，避免
// 两套选择面静默覆盖。无 workflow 绑定完全回退 V12 路径。
package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/yi-nology/argus/internal/bot"
	"github.com/yi-nology/argus/internal/plugin"
	"github.com/yi-nology/argus/internal/reviewflow"
	"github.com/yi-nology/argus/internal/storage"
)

// resolveReviewWorkflow 解析工作流选择；handled=false 表示无绑定（走 V12 路径）。
// dry-run 的 workflow_override 显式试跑优先于仓库绑定（V13-b）。
func (r *Runner) resolveReviewWorkflow(ctx context.Context, task *storage.Task, pr *plugin.PRContext,
	diff *plugin.DiffContext, knobs taskKnobs, impactRisk string) (taskKnobs, *reviewBotPlan, bool, error) {
	if task != nil {
		arts := storage.DecodeJSONMap(task.ArtifactsJSON)
		// dry-run Bot 显式覆盖优先（试跑指定 Bot，不读仓库工作流绑定）。
		if strings.TrimSpace(arts[plugin.ArtifactBotOverride]) != "" {
			return knobs, nil, false, nil
		}
		if raw := strings.TrimSpace(arts[plugin.ArtifactWorkflowOverride]); raw != "" {
			if !task.DryRun {
				return knobs, nil, true, fmt.Errorf("workflow_override 仅允许 dry-run 任务使用")
			}
			wf, version, cfg, err := r.loadWorkflowOverride(ctx, raw)
			if err != nil {
				return knobs, nil, true, err
			}
			// 显式试跑：豁免仓库绑定/互斥检查与 Bot triggers（同 V12 Bot Dry Run），
			// 但保留 workflow when 条件——试跑也要能验证条件路由。
			k, plan, err := r.buildWorkflowPlan(ctx, wf, version, cfg, pr, diff, knobs, true, impactRisk)
			return k, plan, true, err
		}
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
	wf, version, cfg, err := r.loadPublishedWorkflow(ctx, bindings[0].WorkflowID, 0)
	if err != nil {
		return knobs, nil, true, err
	}
	k, plan, err := r.buildWorkflowPlan(ctx, wf, version, cfg, pr, diff, knobs, false, impactRisk)
	return k, plan, true, err
}

// loadWorkflowOverride 解析 workflow dry-run 覆盖（严格 JSON；unknown 字段拒绝）。
// 只接受已发布工作流；version=0 跟随 current_version，>0 固定历史发布快照。
func (r *Runner) loadWorkflowOverride(ctx context.Context, raw string) (*storage.ReviewWorkflow, int, *reviewflow.Config, error) {
	var ov struct {
		WorkflowID string `json:"workflow_id"`
		Version    int    `json:"version"`
	}
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&ov); err != nil {
		return nil, 0, nil, fmt.Errorf("workflow dry-run override 非法: %w", err)
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return nil, 0, nil, fmt.Errorf("workflow dry-run override 含尾随内容")
	}
	if strings.TrimSpace(ov.WorkflowID) == "" {
		return nil, 0, nil, fmt.Errorf("workflow dry-run override 缺少 workflow_id")
	}
	if ov.Version < 0 {
		return nil, 0, nil, fmt.Errorf("workflow dry-run override version 非法: %d", ov.Version)
	}
	return r.loadPublishedWorkflow(ctx, ov.WorkflowID, ov.Version)
}

// loadPublishedWorkflow 读取已发布工作流快照并做与发布口一致的配置校验。
// version=0 使用 current_version。
func (r *Runner) loadPublishedWorkflow(ctx context.Context, workflowID string, version int) (
	*storage.ReviewWorkflow, int, *reviewflow.Config, error) {
	wf, err := r.Store.GetReviewWorkflow(ctx, workflowID)
	if err != nil {
		return nil, 0, nil, fmt.Errorf("工作流不可用: %w", err)
	}
	if wf.Status != bot.StatusPublished || wf.CurrentVersion == 0 {
		return nil, 0, nil, fmt.Errorf("工作流 %q 未发布（status=%s）", wf.Slug, wf.Status)
	}
	if version <= 0 {
		version = wf.CurrentVersion
	}
	snap, err := r.Store.GetReviewWorkflowVersion(ctx, wf.ID, version)
	if err != nil {
		return nil, 0, nil, fmt.Errorf("读取工作流 %q v%d 快照失败: %w", wf.Slug, version, err)
	}
	cfg, err := reviewflow.ParseConfig([]byte(snap.ConfigJSON))
	if err != nil {
		return nil, 0, nil, fmt.Errorf("工作流 %q 配置非法: %w", wf.Slug, err)
	}
	cfg.Normalize()
	if err := cfg.Validate(); err != nil {
		return nil, 0, nil, fmt.Errorf("工作流 %q 配置校验失败: %w", wf.Slug, err)
	}
	if cfg.Slug != wf.Slug {
		return nil, 0, nil, fmt.Errorf("工作流 %q 快照 slug 不一致（%q）", wf.Slug, cfg.Slug)
	}
	return wf, version, &cfg, nil
}

// buildWorkflowPlan 由已发布快照生成步骤计划（条件过滤 + 信任锚 + Selection）。
// skipBotTriggers=true 仅用于 dry-run 显式试跑：workflow when 仍生效。
func (r *Runner) buildWorkflowPlan(ctx context.Context, wf *storage.ReviewWorkflow, version int,
	cfg *reviewflow.Config, pr *plugin.PRContext, diff *plugin.DiffContext, knobs taskKnobs,
	skipBotTriggers bool, impactRisk string) (taskKnobs, *reviewBotPlan, error) {
	env := r.Dispatcher.NewSelectionEnv(ctx)
	files, labels := workflowFilesLabels(diff, pr)
	items := make([]workflowStepItem, 0, len(cfg.Steps))
	for i := range cfg.Steps {
		it, err := r.planWorkflowStep(ctx, cfg.Steps[i], files, labels, pr.EventType, env, skipBotTriggers, impactRisk)
		if err != nil {
			return knobs, nil, err
		}
		// 条件未命中的步骤保留为显式 skipped 节点（依赖边不删除，V13.1）。
		items = append(items, it)
	}
	knobs.reviewExecution = "native"
	knobs.reviewHarness = ""
	plan := buildWorkflowPlanFromItems(wf, version, cfg, items)
	plan.Artifacts[plugin.ArtifactWorkflowSummary] = plan.Summary
	plan.Artifacts[plugin.ArtifactWorkflowSlug] = wf.Slug
	plan.Artifacts[plugin.ArtifactWorkflowVersion] = strconv.Itoa(version)
	return knobs, plan, nil
}
