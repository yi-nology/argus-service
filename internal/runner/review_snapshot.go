// review_snapshot.go —— V13.1 任务级 ReviewPlanSnapshot。
//
// 版本快照（Bot/Workflow）本身已不可变，但「工作流步骤 bot_version=0 跟随
// current」会让同一任务在失败重试时解析出不同执行口径。本文件在任务首次
// 解析计划后冻结 workflow/bot 版本与 head SHA：同 head 重试复用快照，head
// 变化才重新解析（新变更本就该是新任务）。
package runner

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/yi-nology/argus/internal/bot"
	"github.com/yi-nology/argus/internal/plugin"
	"github.com/yi-nology/argus/internal/storage"
	"github.com/yi-nology/argus/internal/workflow/requirement"
)

const reviewPlanSnapshotSchema = 1

type reviewPlanSnapshot struct {
	Schema    int               `json:"schema"`
	TaskID    string            `json:"task_id"`
	HeadSHA   string            `json:"head_sha"`
	Execution string            `json:"execution"` // native|delegated
	Harness   string            `json:"harness,omitempty"`
	Delegated *snapshotBot      `json:"delegated,omitempty"`
	Explicit  bool              `json:"explicit,omitempty"`
	Bots      []snapshotBot     `json:"bots,omitempty"`
	Workflow  *snapshotWorkflow `json:"workflow,omitempty"`
	// PolicyAnchor 绑定 ReviewPolicy 冻结锚 slug@version（#16 后半批次 4：
	// 供报告追溯本任务采用的策略基线；重放反查防漂移为后续增强）。
	PolicyAnchor string    `json:"policy_anchor,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
}

type snapshotBot struct {
	Slug    string `json:"slug"`
	Version int    `json:"version"`
	// ProfileSlug/ProfileVersion 引用的 HarnessProfile 冻结口径（V13.3；
	// 空 = Bot 未引用 profile）。Workflow 步骤暂回落 current（best-effort）。
	ProfileSlug    string `json:"profile_slug,omitempty"`
	ProfileVersion int    `json:"profile_version,omitempty"`
}

type snapshotWorkflow struct {
	ID          string `json:"id,omitempty"`
	Slug        string `json:"slug"`
	Version     int    `json:"version"`
	MaxParallel int    `json:"max_parallel,omitempty"`
	// MaxTokensPerStep 单步 token 预算（V13-c；0 = 不限制）。
	MaxTokensPerStep int            `json:"max_tokens_per_step,omitempty"`
	Steps            []snapshotStep `json:"steps"`
}

type snapshotStep struct {
	ID        string   `json:"id"`
	Bot       string   `json:"bot"`
	Version   int      `json:"version"`
	Mode      string   `json:"mode,omitempty"`
	Needs     []string `json:"needs,omitempty"`
	InputFrom []string `json:"input_from,omitempty"`
	// Delegated 该步为 Harness 完整委派（V13-c）。
	Delegated  bool   `json:"delegated,omitempty"`
	Skipped    bool   `json:"skipped,omitempty"`
	SkipReason string `json:"skip_reason,omitempty"`
}

// parsePlanSnapshot 解析任务 artifacts 里的计划快照（空/非法/版本不符 = nil）。
func parsePlanSnapshot(raw string) *reviewPlanSnapshot {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	var snap reviewPlanSnapshot
	if err := json.Unmarshal([]byte(raw), &snap); err != nil || snap.Schema != reviewPlanSnapshotSchema {
		return nil
	}
	return &snap
}

// replayPlanSnapshot 重放冻结计划；handled=false 表示快照失效（head 变化），
// 调用方应重新解析。Bot/Workflow 已被删除/停用时 fail-closed（handled=true）。
func (r *Runner) replayPlanSnapshot(ctx context.Context, pr *plugin.PRContext,
	snap *reviewPlanSnapshot, knobs taskKnobs) (taskKnobs, *reviewBotPlan, bool, error) {
	if snap == nil {
		return knobs, nil, false, nil
	}
	// head 变了：快照不再代表本次变更。
	if head := strings.TrimSpace(snap.HeadSHA); head != "" && head != strings.TrimSpace(pr.HeadSHA) {
		return knobs, nil, false, nil
	}
	// #16 后半：策略快照锚反查——同 head 重放时冻结 policy 独有维度
	// （advisory/minImpactRisk/锚标识），绑定在两次运行间变化不漂移。
	// 保守边界：severityFloor/findingsCap/reportMode/reportTemplate 是
	// 「policy 提供、repo 可热修」维度，loadTaskKnobs 合并后已无法区分来源，
	// 故不回滚（宁保守——repo 热修优先级更高，回滚会破坏热修语义）。
	if snap.PolicyAnchor != "" {
		if pk := loadAnchoredPolicyKnobs(r, ctx, snap.PolicyAnchor); pk != nil {
			knobs.advisory = pk.Advisory
			knobs.minImpactRisk = pk.MinImpactRisk
			knobs.policyAnchor = pk.Anchor
		} else {
			// 锚版本不可得（策略被删/版本回收）：告警降级当前解析值，
			// 不阻断重放（锚是防漂移增强，非闸门）。
			r.Log.Warn("argus.runner.rpolicy_anchor_unavailable",
				"task", snap.TaskID, "anchor", snap.PolicyAnchor)
		}
	}
	env := r.Dispatcher.NewSelectionEnv(ctx)
	plan := &reviewBotPlan{Artifacts: map[string]string{}, Explicit: snap.Explicit}
	knobs.reviewExecution = snap.Execution
	knobs.reviewHarness = snap.Harness
	if snap.Execution == "delegated" && snap.Delegated == nil {
		return knobs, nil, true, fmt.Errorf("计划快照声明 delegated 但缺少 Bot 身份")
	}

	switch {
	case snap.Delegated != nil:
		item, err := r.loadSnapshotBot(ctx, *snap.Delegated)
		if err != nil {
			return knobs, nil, true, fmt.Errorf("计划快照 delegated Bot %q: %w", snap.Delegated.Slug, err)
		}
		if _, err := r.Dispatcher.HarnessSelectionEnv(env, item.cfg.Harness); err != nil {
			return knobs, nil, true, fmt.Errorf("计划快照 delegated Bot %q: %w", item.cfg.Slug, err)
		}
		knobs.reviewExecution = "delegated"
		knobs.reviewHarness = item.cfg.Harness
		plan.Delegated = true
		plan.Bots = []reviewBotRef{{Slug: item.cfg.Slug, Version: item.version}}
		fillDelegatedPlan(plan, item)

	case snap.Workflow != nil:
		wf := snap.Workflow
		plan.WorkflowSlug = wf.Slug
		plan.WorkflowVer = wf.Version
		plan.WorkflowID = wf.ID
		plan.MaxParallel = wf.MaxParallel
		plan.StepTokenBudget = wf.MaxTokensPerStep
		knobs.reviewExecution = "native"
		knobs.reviewHarness = ""
		for _, st := range wf.Steps {
			step := requirement.OrchestrationStep{
				ID: st.ID, BotSlug: st.Bot, BotVersion: st.Version, Mode: st.Mode,
				Needs: st.Needs, InputFrom: st.InputFrom, Delegated: st.Delegated,
				Skipped: st.Skipped, SkipReason: st.SkipReason,
			}
			if !st.Skipped {
				item, err := r.loadSnapshotBot(ctx, snapshotBot{Slug: st.Bot, Version: st.Version})
				if err != nil {
					return knobs, nil, true, fmt.Errorf("计划快照工作流步骤 %q: %w", st.ID, err)
				}
				sel, err := r.Dispatcher.BotSelectionEnv(env, item.cfg.Harness, reviewBotSpec(item))
				if err != nil {
					return knobs, nil, true, fmt.Errorf("计划快照工作流步骤 %q: %w", st.ID, err)
				}
				step.BotSlug, step.BotVersion, step.Selection = item.cfg.Slug, item.version, sel
				step.Delegated = item.cfg.EffectiveExecutionMode() == bot.ExecutionDelegated
			}
			plan.Orchestration = append(plan.Orchestration, step)
			if step.BotSlug != "" && step.BotVersion > 0 {
				plan.Bots = append(plan.Bots, reviewBotRef{Slug: step.BotSlug, Version: step.BotVersion})
			}
		}
		plan.Summary = workflowPlanSummary(plan.WorkflowSlug, plan.WorkflowVer, plan.Orchestration)
		plan.Artifacts[plugin.ArtifactWorkflowSummary] = plan.Summary
		plan.Artifacts[plugin.ArtifactWorkflowSlug] = plan.WorkflowSlug
		plan.Artifacts[plugin.ArtifactWorkflowVersion] = strconv.Itoa(plan.WorkflowVer)

	default:
		knobs.reviewExecution = "native"
		knobs.reviewHarness = ""
		if snap.Explicit && len(snap.Bots) == 0 {
			plan.Summary = "无 Bot 命中 triggers（本次跳过 Bot 审查）"
			plan.Artifacts[plugin.ArtifactBotSummary] = plan.Summary
			return knobs, plan, true, nil
		}
		if len(snap.Bots) == 0 {
			return knobs, nil, true, fmt.Errorf("计划快照没有可重放的执行体（快照损坏）")
		}
		parts := make([]string, 0, len(snap.Bots))
		for _, ref := range snap.Bots {
			item, err := r.loadSnapshotBot(ctx, ref)
			if err != nil {
				return knobs, nil, true, fmt.Errorf("计划快照 Bot %q: %w", ref.Slug, err)
			}
			if item.cfg.EffectiveExecutionMode() != bot.ExecutionNative {
				return knobs, nil, true, fmt.Errorf("计划快照 Bot %q 已不是 native 模式", ref.Slug)
			}
			sel, err := r.Dispatcher.BotSelectionEnv(env, item.cfg.Harness, reviewBotSpec(item))
			if err != nil {
				return knobs, nil, true, fmt.Errorf("计划快照 Bot %q: %w", ref.Slug, err)
			}
			plan.Selections = append(plan.Selections, sel)
			plan.Bots = append(plan.Bots, reviewBotRef{Slug: item.cfg.Slug, Version: item.version})
			parts = append(parts, fmt.Sprintf("%s@v%d（%s，%s）",
				item.cfg.Slug, item.version, item.cfg.Harness, item.cfg.EffectiveGateMode()))
		}
		plan.Summary = strings.Join(parts, "、")
		plan.Artifacts[plugin.ArtifactBotSummary] = plan.Summary
	}
	return knobs, plan, true, nil
}

// loadSnapshotBot 按快照锚点重载 Bot（bot 版本 + 引用的 profile 版本均冻结）。
// ProfileSlug 为空且 Bot 现配置引用了 profile：旧快照无冻结口径，回落 current
// （best-effort，仅 workflow 步骤路径可能命中）。
func (r *Runner) loadSnapshotBot(ctx context.Context, ref snapshotBot) (reviewBotItem, error) {
	rb, err := r.Store.GetReviewBotBySlug(ctx, strings.TrimSpace(ref.Slug))
	if err != nil {
		return reviewBotItem{}, fmt.Errorf("bot %q 不可用: %w", ref.Slug, err)
	}
	it, err := r.loadBotConfigItem(ctx, rb.ID, ref.Version)
	if err != nil {
		return it, err
	}
	profileSlug, profileVersion := ref.ProfileSlug, ref.ProfileVersion
	if profileSlug == "" && it.cfg.HarnessProfile != "" {
		profileSlug, profileVersion = it.cfg.HarnessProfile, 0
	}
	if profileSlug == "" {
		return it, nil
	}
	pcfg, pver, perr := loadHarnessProfileItem(r, ctx, profileSlug, profileVersion)
	if perr != nil {
		return reviewBotItem{}, fmt.Errorf("计划快照 harness profile %q: %w", profileSlug, perr)
	}
	if pcfg.Harness != it.rb.Harness {
		return reviewBotItem{}, fmt.Errorf("计划快照 harness profile %q 绑定在 %q（Bot harness 是 %q）",
			profileSlug, pcfg.Harness, it.rb.Harness)
	}
	it.profile, it.profileVersion = pcfg, pver
	return it, nil
}

// savePlanSnapshot 首次解析成功后冻结计划（失败只告警，不影响本次审查）。
func (r *Runner) savePlanSnapshot(ctx context.Context, task *storage.Task, pr *plugin.PRContext,
	knobs taskKnobs, plan *reviewBotPlan) {
	if r == nil || r.Store == nil || task == nil || plan == nil || task.DryRun {
		return
	}
	snap := &reviewPlanSnapshot{
		Schema:       reviewPlanSnapshotSchema,
		TaskID:       task.ID,
		HeadSHA:      strings.TrimSpace(pr.HeadSHA),
		Execution:    knobs.reviewExecution,
		Harness:      knobs.reviewHarness,
		Explicit:     plan.Explicit,
		PolicyAnchor: knobs.policyAnchor,
		CreatedAt:    time.Now().UTC(),
	}
	if plan.Delegated && len(plan.Bots) == 1 {
		snap.Delegated = &snapshotBot{Slug: plan.Bots[0].Slug, Version: plan.Bots[0].Version,
			ProfileSlug: plan.Bots[0].ProfileSlug, ProfileVersion: plan.Bots[0].ProfileVersion}
	}
	if plan.WorkflowSlug != "" {
		wf := &snapshotWorkflow{
			ID: plan.WorkflowID, Slug: plan.WorkflowSlug, Version: plan.WorkflowVer,
			MaxParallel: plan.MaxParallel, MaxTokensPerStep: plan.StepTokenBudget,
		}
		for _, st := range plan.Orchestration {
			wf.Steps = append(wf.Steps, snapshotStep{
				ID: st.ID, Bot: st.BotSlug, Version: st.BotVersion, Mode: st.Mode,
				Needs: st.Needs, InputFrom: st.InputFrom, Delegated: st.Delegated,
				Skipped: st.Skipped, SkipReason: st.SkipReason,
			})
		}
		snap.Workflow = wf
	}
	if !plan.Delegated {
		for _, ref := range plan.Bots {
			snap.Bots = append(snap.Bots, snapshotBot(ref))
		}
	}
	raw, err := json.Marshal(snap)
	if err != nil {
		return
	}
	if err := r.Store.MergeTaskArtifacts(ctx, task.ID,
		map[string]string{plugin.ArtifactReviewPlanSnapshot: string(raw)}); err != nil && r.Log != nil {
		r.Log.Warn("argus.runner.plan_snapshot_save_failed", "task", task.ID, "error", err.Error())
	}
}

// fillDelegatedPlan 委派计划的任务级注入（fresh/replay 共用，避免两处漂移）。
// #289：执行画像与原生 Bot 同源（reviewBotSpec）——profile 覆盖 timeout/
// max_review_n/effort，engine_params 经 ArtifactBotEngineParams 转发给 OCR
// 等专岗适配器；此前直接用 Bot 默认执行画像，delegated 忽略 profile 与引擎参数。
func fillDelegatedPlan(plan *reviewBotPlan, it reviewBotItem) {
	spec := reviewBotSpec(it)
	plan.Artifacts[plugin.ArtifactBotInstructions] = spec.Instructions
	plan.Artifacts[plugin.ArtifactBotSlug] = it.cfg.Slug
	plan.Artifacts[plugin.ArtifactBotVersion] = strconv.Itoa(it.version)
	plan.Artifacts[plugin.ArtifactBotGateMode] = it.cfg.EffectiveGateMode()
	plan.Artifacts[plugin.ArtifactBotTimeoutSeconds] = strconv.Itoa(spec.TimeoutSeconds)
	plan.Artifacts[plugin.ArtifactBotReviewN] = strconv.Itoa(spec.MaxReviewN)
	if ep := strings.TrimSpace(spec.EngineParamsJSON); ep != "" {
		plan.Artifacts[plugin.ArtifactBotEngineParams] = ep
	}
	plan.Summary = fmt.Sprintf("%s@v%d（%s，delegated）", it.cfg.Slug, it.version, it.cfg.Harness)
	plan.Artifacts[plugin.ArtifactBotSummary] = plan.Summary
}
