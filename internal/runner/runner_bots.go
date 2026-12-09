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
	"github.com/yi-nology/argus/internal/hprofile"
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
	rb      *storage.ReviewBot
	cfg     bot.Config
	version int // 实际加载的版本（>0；dry-run 历史版本与绑定 current 统一口径）
	// profile 引用的 HarnessProfile（cfg.HarnessProfile 非空时解析；缺失/未发布/
	// harness 不匹配 fail-closed）。执行画像以 profile 为准（bot.execution 忽略）。
	profile        *hprofile.Config
	profileVersion int
	bind           storage.ReviewBotBinding
}

// reviewBotPlan 一次任务解析出的 Bot/工作流执行计划。
type reviewBotPlan struct {
	Selections []dispatch.Selection
	Artifacts  map[string]string
	Summary    string
	Delegated  bool
	// Explicit 绑定存在但 triggers 过滤后为空：R4 必须显式空选择集，
	// 不得回退 SelectCtx（绑定=替换语义，V12 设计 §11.1）。
	Explicit bool
	// V13-a 工作流计划：WorkflowSlug 非空时 R4 走拓扑编排。
	WorkflowSlug string
	WorkflowVer  int
	WorkflowID   string
	MaxParallel  int
	// StepTokenBudget 工作流单步 token 预算（V13-c；0 = 不限制）。
	StepTokenBudget int
	Orchestration   []requirement.OrchestrationStep
	// Bots 计划涉及的 Bot 身份（slug@version；V13.1 ReviewPlanSnapshot 锚点）。
	Bots []reviewBotRef
}

// reviewBotRef 计划快照里的 Bot 版本锚点（slug 不可变，version 冻结；
// Profile* 为引用的 HarnessProfile 冻结口径，V13.3）。
type reviewBotRef struct {
	Slug           string
	Version        int
	ProfileSlug    string
	ProfileVersion int
}

// loadReviewBotItem 加载 Bot 与指定版本配置（version<=0 = current_version），
// 并解析 bot 引用的 HarnessProfile（profile 版本跟随 current；快照重放走
// loadBotItemWithProfile 冻结版本）。
func (r *Runner) loadReviewBotItem(ctx context.Context, botID string, version int) (reviewBotItem, error) {
	it, err := r.loadBotConfigItem(ctx, botID, version)
	if err != nil {
		return reviewBotItem{}, err
	}
	if it.cfg.HarnessProfile == "" {
		return it, nil
	}
	pcfg, pver, perr := loadHarnessProfileItem(r, ctx, it.cfg.HarnessProfile, 0)
	if perr != nil {
		return reviewBotItem{}, perr
	}
	if pcfg.Harness != it.rb.Harness {
		return reviewBotItem{}, fmt.Errorf("bot %q 引用的 harness profile %q 绑定在 %q（Bot harness 是 %q），拒绝执行",
			it.rb.Slug, it.cfg.HarnessProfile, pcfg.Harness, it.rb.Harness)
	}
	it.profile, it.profileVersion = pcfg, pver
	return it, nil
}

// loadBotConfigItem 只装载 Bot 行 + 版本配置（不带 profile 解析；缓存面）。
func (r *Runner) loadBotConfigItem(ctx context.Context, botID string, version int) (reviewBotItem, error) {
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
		return reviewBotItem{rb: rb, cfg: cfg, version: version}, nil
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
	return reviewBotItem{rb: rb, cfg: cfg, version: version}, nil
}

// resolveReviewBots 读取当前任务/PR 的 Bot 选择并生成执行计划。
// 优先级：任务级计划快照（同 head 重试）> dry-run 的 bot_override > 仓库绑定；
// 无任何来源返回 nil plan。新鲜解析成功后落快照，供重试冻结版本口径。
// opts 提供计划期输入（V13-c：影响面风险；快照重放不重新评估——计划已冻结）。
func (r *Runner) resolveReviewBots(ctx context.Context, task *storage.Task, pr *plugin.PRContext,
	diff *plugin.DiffContext, knobs taskKnobs, opts ...planOption) (taskKnobs, *reviewBotPlan, error) {
	var po planOptions
	for _, o := range opts {
		if o != nil {
			o(&po)
		}
	}
	if r == nil || r.Store == nil || r.Dispatcher == nil || pr == nil {
		return knobs, nil, nil
	}
	if pr.Platform == "" || pr.Owner == "" || pr.Repo == "" {
		return knobs, nil, nil
	}
	if task != nil && !task.DryRun {
		raw := storage.DecodeJSONMap(task.ArtifactsJSON)[plugin.ArtifactReviewPlanSnapshot]
		if snap := parsePlanSnapshot(raw); snap != nil && (snap.TaskID == "" || snap.TaskID == task.ID) {
			if k, plan, handled, err := r.replayPlanSnapshot(ctx, pr, snap, knobs); handled {
				return k, plan, err
			}
		}
	}
	knobs, plan, err := r.resolveReviewBotsFresh(ctx, task, pr, diff, knobs, po.impactRisk)
	if err != nil || plan == nil || task == nil || task.DryRun {
		return knobs, plan, err
	}
	r.savePlanSnapshot(ctx, task, pr, knobs, plan)
	return knobs, plan, nil
}

// resolveReviewBotsFresh 新鲜解析（无快照/快照失效/head 变化时）。
// 优先级：dry-run 的 bot_override > 仓库绑定；无任何来源返回 nil plan。
// 绑定来源先过 triggers（V12 设计 §11.1）；dry-run override 显式指定 Bot，豁免触发条件。
func (r *Runner) resolveReviewBotsFresh(ctx context.Context, task *storage.Task, pr *plugin.PRContext,
	diff *plugin.DiffContext, knobs taskKnobs, impactRisk string) (taskKnobs, *reviewBotPlan, error) {
	if r == nil || r.Store == nil || r.Dispatcher == nil || pr == nil {
		return knobs, nil, nil
	}
	if pr.Platform == "" || pr.Owner == "" || pr.Repo == "" {
		return knobs, nil, nil
	}
	// V13-a：仓库工作流绑定优先（与 Bot 绑定互斥；dry-run Bot override 豁免）。
	if knobs, plan, handled, err := r.resolveReviewWorkflow(ctx, task, pr, diff, knobs, impactRisk); handled {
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
		plan.Bots = []reviewBotRef{{Slug: it.cfg.Slug, Version: it.version,
			ProfileSlug: it.cfg.HarnessProfile, ProfileVersion: it.profileVersion}}
		fillDelegatedPlan(plan, it)
		return knobs, plan, nil
	}

	// native：Bot 绑定显式接管选择面（覆盖仓库级 delegated 旋钮）。
	knobs.reviewExecution = "native"
	knobs.reviewHarness = ""
	parts := make([]string, 0, len(natives))
	for _, it := range natives {
		sel, err := r.Dispatcher.BotSelectionEnv(env, it.cfg.Harness, reviewBotSpec(it))
		if err != nil {
			return knobs, nil, fmt.Errorf("bot %q: %w", it.cfg.Slug, err)
		}
		plan.Selections = append(plan.Selections, sel)
		plan.Bots = append(plan.Bots, reviewBotRef{Slug: it.cfg.Slug, Version: it.version,
			ProfileSlug: it.cfg.HarnessProfile, ProfileVersion: it.profileVersion})
		parts = append(parts, fmt.Sprintf("%s@v%d（%s，%s）",
			it.cfg.Slug, it.version, it.cfg.Harness, it.cfg.EffectiveGateMode()))
	}
	plan.Summary = strings.Join(parts, "、")
	plan.Artifacts[plugin.ArtifactBotSummary] = plan.Summary
	return knobs, plan, nil
}

// reviewBotSpec Bot 运行参数（原生/委派/快照重放三处共用，避免口径漂移）。
// 引用 HarnessProfile 时执行画像整体以 profile 为准（bot.execution 忽略）。
func reviewBotSpec(it reviewBotItem) dispatch.BotSpec {
	timeout := it.cfg.Execution.EffectiveTimeoutSeconds()
	reviewN := it.cfg.Execution.EffectiveMaxReviewN()
	if it.profile != nil {
		timeout = it.profile.Execution.EffectiveTimeoutSeconds()
		reviewN = it.profile.Execution.EffectiveMaxReviewN()
	}
	return dispatch.BotSpec{
		Slug:           it.cfg.Slug,
		Version:        it.version,
		Instructions:   it.cfg.Instructions,
		GateMode:       it.cfg.EffectiveGateMode(),
		Advisory:       it.cfg.EffectiveGateMode() == bot.GateAdvisory,
		TimeoutSeconds: timeout,
		MaxReviewN:     reviewN,
	}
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

// reviewBotTriggerHit 条件命中判定：同类型值 OR；类型间由 match 控制——
// any（缺省）任一已配置类型命中即参与；all 每个已配置类型都必须命中。
// Events 配置但 eventType 为空（CLI/手动任务）视为命中，避免手工任务被静默跳过。
func reviewBotTriggerHit(t bot.Triggers, files, labels []string, eventType string) bool {
	if len(t.Paths) == 0 && len(t.Labels) == 0 && len(t.Events) == 0 {
		return false
	}
	pathHit := len(t.Paths) == 0 || plugin.MatchAnyGlob(t.Paths, files)
	labelHit := len(t.Labels) == 0 || plugin.ListOverlap(t.Labels, labels)
	eventHit := len(t.Events) == 0 || eventType == "" || slices.Contains(t.Events, eventType)
	if t.EffectiveMatch() == bot.MatchAll {
		return pathHit && labelHit && eventHit
	}
	return (len(t.Paths) > 0 && pathHit) ||
		(len(t.Labels) > 0 && labelHit) ||
		(len(t.Events) > 0 && eventHit)
}

// loadHarnessProfileItem 加载 HarnessProfile（version<=0 = current_version）
// 并解析版本快照。发布快照不可变；缺失/未发布 fail-closed（harness 归属匹配
// 由调用方校验——错误信息需要 bot 侧上下文）。包级函数：Runner 实质方法数
// 受 archcheck 阈值约束。
func loadHarnessProfileItem(r *Runner, ctx context.Context, slug string, version int) (*hprofile.Config, int, error) {
	row, err := r.Store.GetHarnessProfileBySlug(ctx, strings.TrimSpace(slug))
	if err != nil {
		return nil, 0, fmt.Errorf("harness profile %q 不可用: %w", slug, err)
	}
	if row.Status != hprofile.StatusPublished || row.CurrentVersion == 0 {
		return nil, 0, fmt.Errorf("harness profile %q 未发布（status=%s）", slug, row.Status)
	}
	if version <= 0 {
		version = row.CurrentVersion
	}
	snap, err := r.Store.GetHarnessProfileVersion(ctx, row.ID, version)
	if err != nil {
		return nil, 0, fmt.Errorf("读取 harness profile %q v%d 快照失败: %w", slug, version, err)
	}
	cfg, err := hprofile.ParseConfig([]byte(snap.ConfigJSON))
	if err != nil {
		return nil, 0, fmt.Errorf("harness profile %q 配置非法: %w", slug, err)
	}
	cfg.Normalize()
	return &cfg, version, nil
}
