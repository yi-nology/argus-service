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
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/yi-nology/argus/internal/bot"
	"github.com/yi-nology/argus/internal/dispatch"
	"github.com/yi-nology/argus/internal/plugin"
	"github.com/yi-nology/argus/internal/storage"
	"github.com/yi-nology/argus/internal/workflow/requirement"
)

// runnerBotCfgCacheMax 缓存条目上限（Bot 数 × 常用版本，量级很小；
// 超限整表清零而非 LRU——重建成本 = 一次 DB 读 + JSON 解析）。
const runnerBotCfgCacheMax = 256

// runnerBotCfgCache 不可变发布快照缓存（key = botID@version）。
// 零值可用；并发安全。版本快照没有更新 API，缓存无失效问题；
// Bot 软删/停用由调用方先读 bot 行（GetReviewBot）拦截。
type runnerBotCfgCache struct {
	mu sync.Mutex
	m  map[string]bot.Config
}

func (c *runnerBotCfgCache) get(key string) (bot.Config, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	cfg, ok := c.m[key]
	return cfg, ok
}

func (c *runnerBotCfgCache) put(key string, cfg bot.Config) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.m == nil {
		c.m = make(map[string]bot.Config, 16)
	}
	if len(c.m) >= runnerBotCfgCacheMax {
		clear(c.m)
	}
	c.m[key] = cfg
}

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
	// Explicit 绑定存在但 triggers 过滤后为空：R4 必须显式空选择集，
	// 不得回退 SelectCtx（绑定=替换语义，V12 设计 §11.1）。
	Explicit bool
	// V13-a 工作流计划：WorkflowSlug 非空时 R4 走拓扑编排。
	WorkflowSlug  string
	WorkflowVer   int
	MaxParallel   int
	Orchestration []requirement.OrchestrationStep
}

// loadReviewBotItem 加载 Bot 与指定版本配置（version<=0 = current_version）。
// 版本快照不可变：命中 (botID@version) 缓存时跳过 DB 快照读 + JSON 解析。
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
	cacheKey := rb.ID + "@" + strconv.Itoa(version)
	if cfg, ok := r.botCfgCache.get(cacheKey); ok {
		return reviewBotItem{rb: rb, cfg: cfg}, nil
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
	r.botCfgCache.put(cacheKey, cfg)
	return reviewBotItem{rb: rb, cfg: cfg}, nil
}

// resolveReviewBots 读取当前任务/PR 的 Bot 选择并生成执行计划。
// 优先级：dry-run 的 bot_override > 仓库绑定；无任何来源返回 nil plan。
// 绑定来源先过 triggers（V12 设计 §11.1）；dry-run override 显式指定 Bot，豁免触发条件。
func (r *Runner) resolveReviewBots(ctx context.Context, task *storage.Task, pr *plugin.PRContext,
	diff *plugin.DiffContext, knobs taskKnobs) (taskKnobs, *reviewBotPlan, error) {
	if r == nil || r.Store == nil || r.Dispatcher == nil || pr == nil {
		return knobs, nil, nil
	}
	if pr.Platform == "" || pr.Owner == "" || pr.Repo == "" {
		return knobs, nil, nil
	}
	// V13-a：仓库工作流绑定优先（与 Bot 绑定互斥；dry-run Bot override 豁免）。
	if knobs, plan, handled, err := r.resolveReviewWorkflow(ctx, task, pr, diff, knobs); handled {
		return knobs, plan, err
	}
	items := make([]reviewBotItem, 0, 4)
	fromOverride := false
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
			fromOverride = true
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
	if !fromOverride {
		items = filterReviewBotsByTriggers(items, diff, pr)
		if len(items) == 0 {
			// 绑定存在但无 Bot 命中：替换语义下必须显式空选择集，
			// 不能让 R4 回退 SelectCtx（否则等于忽略绑定）。
			knobs.reviewExecution = "native"
			knobs.reviewHarness = ""
			plan := &reviewBotPlan{Artifacts: map[string]string{}, Explicit: true,
				Summary: "无 Bot 命中 triggers（本次跳过 Bot 审查）"}
			plan.Artifacts[plugin.ArtifactBotSummary] = plan.Summary
			return knobs, plan, nil
		}
	}

	// 覆盖层快照整任务读一次：N 个绑定 Bot 共享同一生效值视图（O(N) → O(1) DB 读）。
	// 放在确认有候选 Bot 之后——无绑定的仓库不付这次 DB 读。
	env := r.Dispatcher.NewSelectionEnv(ctx)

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
		if _, err := r.Dispatcher.HarnessSelectionEnv(env, it.cfg.Harness); err != nil {
			return knobs, nil, fmt.Errorf("delegated Bot %q: %w", it.cfg.Slug, err)
		}
		knobs.reviewExecution = "delegated"
		knobs.reviewHarness = it.cfg.Harness
		plan.Delegated = true
		plan.Artifacts[plugin.ArtifactBotInstructions] = it.cfg.Instructions
		plan.Artifacts[plugin.ArtifactBotSlug] = it.cfg.Slug
		plan.Artifacts[plugin.ArtifactBotVersion] = strconv.Itoa(it.rb.CurrentVersion)
		plan.Artifacts[plugin.ArtifactBotGateMode] = it.cfg.EffectiveGateMode()
		plan.Artifacts[plugin.ArtifactBotTimeoutSeconds] = strconv.Itoa(it.cfg.Execution.EffectiveTimeoutSeconds())
		plan.Artifacts[plugin.ArtifactBotReviewN] = strconv.Itoa(it.cfg.Execution.EffectiveMaxReviewN())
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
			Slug:           it.cfg.Slug,
			Version:        it.rb.CurrentVersion,
			Instructions:   it.cfg.Instructions,
			GateMode:       it.cfg.EffectiveGateMode(),
			Advisory:       it.cfg.EffectiveGateMode() == bot.GateAdvisory,
			TimeoutSeconds: it.cfg.Execution.EffectiveTimeoutSeconds(),
			MaxReviewN:     it.cfg.Execution.EffectiveMaxReviewN(),
		}
		sel, err := r.Dispatcher.BotSelectionEnv(env, it.cfg.Harness, spec)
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

// filterReviewBotsByTriggers 按 V12 设计 §11.1 过滤绑定 Bot：
// paths/labels/events 任一命中即参与；三者全空 = 永不触发。
//
// 与插件 Trigger.Match 的差异是刻意的：插件默认面「全空 = 总是触发」，
// Bot 是显式绑定的专家，未声明条件时不应自动接管整个仓库。
func filterReviewBotsByTriggers(items []reviewBotItem, diff *plugin.DiffContext, pr *plugin.PRContext) []reviewBotItem {
	var files []string
	if diff != nil {
		files = make([]string, 0, len(diff.Files))
		for _, f := range diff.Files {
			files = append(files, f.Path)
		}
	}
	kept := make([]reviewBotItem, 0, len(items))
	for _, it := range items {
		if reviewBotTriggerHit(it.cfg.Triggers, files, pr.Labels, pr.EventType) {
			kept = append(kept, it)
		}
	}
	return kept
}

// reviewBotTriggerHit 条件命中判定（类型间 OR，类型内 OR——任一值命中即参与）。
// Events 配置但 eventType 为空（CLI/手动任务）视为命中，避免手工任务被静默跳过。
func reviewBotTriggerHit(t bot.Triggers, files, labels []string, eventType string) bool {
	if len(t.Paths) == 0 && len(t.Labels) == 0 && len(t.Events) == 0 {
		return false
	}
	if len(t.Paths) > 0 && plugin.MatchAnyGlob(t.Paths, files) {
		return true
	}
	if len(t.Labels) > 0 && plugin.ListOverlap(t.Labels, labels) {
		return true
	}
	if len(t.Events) > 0 && (eventType == "" || slices.Contains(t.Events, eventType)) {
		return true
	}
	return false
}
