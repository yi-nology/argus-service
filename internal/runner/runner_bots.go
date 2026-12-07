// runner_bots.go —— V12-b 仓库绑定 Bot 的运行时解析：binding → 显式选择集
// 或 delegated 路由；无绑定完全回退既有选择面。
//
// fail-closed：绑定 Bot 未发布/已删除/harness 不可用、同仓多个 delegated、
// native 与 delegated 混绑——任务失败并给出可读原因，不静默跳过或回退。

package runner

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/yi-nology/argus/internal/bot"
	"github.com/yi-nology/argus/internal/dispatch"
	"github.com/yi-nology/argus/internal/plugin"
	"github.com/yi-nology/argus/internal/storage"
)

type reviewBotItem struct {
	rb   *storage.ReviewBot
	cfg  bot.Config
	bind storage.ReviewBotBinding
}

type reviewBotPlan struct {
	Selections []dispatch.Selection
	Artifacts  map[string]string
	Summary    string
	Delegated  bool
}

// loadReviewBotItem 加载 Bot 与指定版本配置（version<=0 = current_version）。
func (r *Runner) loadReviewBotItem(ctx context.Context, botID string, version int) (reviewBotItem, error) {
	rb, err := r.Store.GetReviewBot(ctx, botID)
	if err != nil {
		return reviewBotItem{}, fmt.Errorf("bot %s 不可用: %w", botID, err)
	}
	if rb.Status != bot.StatusPublished || rb.CurrentVersion == 0 {
		return reviewBotItem{}, fmt.Errorf("bot %q 未发布（status=%s）", rb.Slug, rb.Status)
	}
	if version <= 0 {
		version = rb.CurrentVersion
	}
	snap, err := r.Store.GetReviewBotVersion(ctx, rb.ID, version)
	if err != nil {
		return reviewBotItem{}, fmt.Errorf("读取 Bot %q v%d 快照失败: %w", rb.Slug, version, err)
	}
	cfg, err := bot.ParseConfig([]byte(snap.ConfigJSON))
	if err != nil {
		return reviewBotItem{}, fmt.Errorf("bot %q 配置非法: %w", rb.Slug, err)
	}
	cfg.Normalize()
	return reviewBotItem{rb: rb, cfg: cfg}, nil
}

// resolveReviewBots 读取当前任务/PR 的 Bot 选择并生成执行计划。
// 优先级：dry-run 的 bot_override > 仓库绑定；无任何来源返回 nil plan。
func (r *Runner) resolveReviewBots(ctx context.Context, task *storage.Task, pr *plugin.PRContext, knobs taskKnobs) (taskKnobs, *reviewBotPlan, error) {
	if r == nil || r.Store == nil || r.Dispatcher == nil || pr == nil {
		return knobs, nil, nil
	}
	if pr.Platform == "" || pr.Owner == "" || pr.Repo == "" {
		return knobs, nil, nil
	}
	items := make([]reviewBotItem, 0, 4)
	// V12-c dry-run 覆盖：只跑指定 Bot（不读仓库绑定）。
	if task != nil {
		if raw := strings.TrimSpace(storage.DecodeJSONMap(task.ArtifactsJSON)[plugin.ArtifactBotOverride]); raw != "" {
			var ov struct {
				BotID   string `json:"bot_id"`
				Version int    `json:"version"`
			}
			if err := json.Unmarshal([]byte(raw), &ov); err != nil {
				return knobs, nil, fmt.Errorf("bot dry-run override 非法: %w", err)
			}
			it, err := r.loadReviewBotItem(ctx, ov.BotID, ov.Version)
			if err != nil {
				return knobs, nil, err
			}
			items = append(items, it)
		}
	}
	if len(items) == 0 {
		bindings, err := r.Store.ListReviewBotBindingsForRepo(ctx, pr.Platform, pr.Owner, pr.Repo)
		if err != nil {
			return knobs, nil, fmt.Errorf("读取 ReviewBot 绑定失败: %w", err)
		}
		if len(bindings) == 0 {
			return knobs, nil, nil
		}
		for i := range bindings {
			b := bindings[i]
			it, err := r.loadReviewBotItem(ctx, b.BotID, 0)
			if err != nil {
				return knobs, nil, err
			}
			it.bind = b
			items = append(items, it)
		}
	}

	var delegated, natives []reviewBotItem
	for _, it := range items {
		switch it.cfg.EffectiveExecutionMode() {
		case bot.ExecutionDelegated:
			delegated = append(delegated, it)
		default:
			natives = append(natives, it)
		}
	}
	if len(delegated) > 1 {
		return knobs, nil, fmt.Errorf("同一仓库绑定了 %d 个 delegated Bot（V12 只允许 1 个）", len(delegated))
	}
	if len(delegated) == 1 && len(natives) > 0 {
		return knobs, nil, fmt.Errorf("同一仓库混绑 native 与 delegated Bot（V12 不支持，留待 V13 编排）")
	}

	plan := &reviewBotPlan{Artifacts: map[string]string{}}
	if len(delegated) == 1 {
		it := delegated[0]
		if _, err := r.Dispatcher.HarnessSelection(ctx, it.cfg.Harness); err != nil {
			return knobs, nil, fmt.Errorf("delegated Bot %q: %w", it.cfg.Slug, err)
		}
		knobs.reviewExecution = "delegated"
		knobs.reviewHarness = it.cfg.Harness
		plan.Delegated = true
		plan.Artifacts[plugin.ArtifactBotInstructions] = it.cfg.Instructions
		plan.Artifacts[plugin.ArtifactBotSlug] = it.cfg.Slug
		plan.Artifacts[plugin.ArtifactBotVersion] = strconv.Itoa(it.rb.CurrentVersion)
		plan.Artifacts[plugin.ArtifactBotGateMode] = it.cfg.EffectiveGateMode()
		plan.Summary = fmt.Sprintf("%s@v%d（%s，delegated）", it.cfg.Slug, it.rb.CurrentVersion, it.cfg.Harness)
		plan.Artifacts[plugin.ArtifactBotSummary] = plan.Summary
		return knobs, plan, nil
	}

	// native：Bot 绑定显式接管选择面（覆盖仓库级 delegated 旋钮）。
	knobs.reviewExecution = "native"
	knobs.reviewHarness = ""
	parts := make([]string, 0, len(natives))
	for _, it := range natives {
		spec := dispatch.BotSpec{
			Slug:         it.cfg.Slug,
			Version:      it.rb.CurrentVersion,
			Instructions: it.cfg.Instructions,
			GateMode:     it.cfg.EffectiveGateMode(),
			Advisory:     it.cfg.EffectiveGateMode() == bot.GateAdvisory,
		}
		sel, err := r.Dispatcher.BotSelection(ctx, it.cfg.Harness, spec)
		if err != nil {
			return knobs, nil, fmt.Errorf("bot %q: %w", it.cfg.Slug, err)
		}
		plan.Selections = append(plan.Selections, sel)
		parts = append(parts, fmt.Sprintf("%s@v%d（%s，%s）",
			it.cfg.Slug, it.rb.CurrentVersion, it.cfg.Harness, it.cfg.EffectiveGateMode()))
	}
	plan.Summary = strings.Join(parts, "、")
	plan.Artifacts[plugin.ArtifactBotSummary] = plan.Summary
	return knobs, plan, nil
}
