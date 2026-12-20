package bootstrap

import (
	"context"
	"github.com/yi-nology/argus/internal/argusctx"
	"strings"
	"sync"
	"time"

	"github.com/oekit/logx"
	"github.com/yi-nology/go-git-platform/provider"
	"github.com/yi-nology/go-git-platform/runtime"
	"golang.org/x/sync/errgroup"

	"github.com/yi-nology/argus/internal/config"
	"github.com/yi-nology/argus/internal/obs"
	"github.com/yi-nology/argus/internal/pollertask"
	"github.com/yi-nology/argus/internal/storage"
)

// webhook_ensure.go —— 启动期 webhook 幂等确保（v5.4.1，tech-debt WebhookConfigManager
// 功能机会落地）：ARGUS_ENSURE_WEBHOOK=1 + ARGUS_PUBLIC_URL 时，对 PollRepos 逐仓
// 确保 {PublicURL}/webhook/{platform} 回调存在（不存在建、同 URL 事件集漂移则重建）。
//
// secret 自愈（v5.5.1 收编 gp#34 → EnsureSecretAlwaysUpdate）：平台侧 secret
// write-only 不可比对，EnsureSecretMode=always-update 使「URL+事件集匹配即重写
// secret」，轮换收敛收进单次 ensure 往返（此前的后置 UpdateWebhook 补写
// workaround 已随上游收编删除）。
//
// 失败仅告警不阻塞启动：webhook 是主任务源，poller 兜底仍在。整体异步（GoSafe +
// 60s 上界），不延迟就绪。

// ensureOverallTimeout 确保通道整体上界（并发上界见 ensureConcurrencyLimit：
// List+Ensure+Update 至多三次 API 往返/仓；仓库多时整体封顶防拖慢启动外围）。
const ensureOverallTimeout = 60 * time.Second

// ensurePerRepoTimeout 单仓上界。
const ensurePerRepoTimeout = 20 * time.Second

// ensureLeaseTTL 多副本 ensure 单飞租约的 ttl（v5.4.8）：与整体上界同量级，
// 跑完即 Release；实例崩溃时租约自然过期，不阻塞他副本补位。
const ensureLeaseTTL = 2 * time.Minute

// webhookEnsureSweepInterval 周期巡检间隔（timertask cron 条目，仅轮询形态环境
// 挂载）：secret 轮换/事件集漂移的周期自愈面，与启动期一次性 ensure 并存。
const webhookEnsureSweepInterval = 6 * time.Hour

// webhookEvents 平台原生默认事件词表。SDK 后端对 Events 的映射各不相同：
// gitea/forgejo 原样透传（试点脚本 pull_request_only+issue_comment 实弹验证）；
// github 原生两词；gitee 经 giteeHookEventFlags 映射（pull_request→merge_requests
// 族、comment→note 族）；gitlab 三族映射（merge_request + note——v0.101.1 起
// SDK 支持 note/comment 词，#32 缺口已修，GitLab 评论命令链路 SDK 面闭环）；
// gitcode 写侧规范词（gitcodeHookEventFlags，issue #85 单名收敛：pull_request→
// merge_requests_events、note→note_events）；tencent_code（工蜂）merge_request/note
// 族（merge_requests/pull_request/cr、issue_comment/comment 皆为同族别名）。
// 词表须覆盖 config.SupportedPlatforms 全集（webhook_ensure_test 完备性用例钉）；
// 平台不在表内且未配覆盖时跳过（错词表整条 webhook 被平台拒收，宁可不建）。
var webhookEvents = map[string][]string{
	"gitea":        {"pull_request_only", "issue_comment"},
	"forgejo":      {"pull_request_only", "issue_comment"},
	"github":       {"pull_request", "issue_comment"},
	"gitee":        {"pull_request", "comment"},
	"gitlab":       {"merge_request", "note"},
	"gitcode":      {"pull_request", "note"},
	"tencent_code": {"merge_request", "note"},
}

// eventsFor 平台事件集：显式覆盖（ARGUS_<P>_WEBHOOK_EVENTS 逗号分隔）优先，
// 否则内置默认；两者皆无返回 nil（调用方跳过并告警）。
func eventsFor(pc config.PlatformConfig, platform string) []string {
	if raw := strings.TrimSpace(pc.WebhookEvents); raw != "" {
		parts := strings.Split(raw, ",")
		out := make([]string, 0, len(parts))
		for _, p := range parts {
			if p = strings.TrimSpace(p); p != "" {
				out = append(out, p)
			}
		}
		return out
	}
	return webhookEvents[platform]
}

// ensureWebhooks 逐仓幂等确保。targets 复用 poller 的仓库清单（既有任务源事实
// 标准）；无 token/secret/事件词表的组合跳过并告警。
// ensureSummary ensure动作计数（测试可观测面；conflict 与 failed 分列——
// v0.137 红利：409 并发修改非故障）。
type ensureSummary struct {
	created, updated, unchanged, conflict, failed int
}

// tenantProfileResolve 租户归属反查（#82）：返回坐标的租户 profile/ID；
// found=false = 无映射（default 租户）。nil = 存储不可用（全 default 形态）。
type tenantProfileResolve func(platform, owner, repo string) (config.TenantProfile, string, bool)

// ensure 结果 outcome 词表（word_tables distinct 域：与任务状态同形不同义
// 的 "failed" 在此另起名字——计数标签/日志字段全走本组）。
const (
	ensureOutcomeFailed = "failed"
)

// ensureWebhooksTenant 逐仓幂等确保（并发上界 ensureConcurrencyLimit）。
// targets 复用 poller 的仓库清单（既有任务源事实标准）；无 token/secret/事件
// 词表的组合跳过并告警。单仓失败不中断整轮（与串行语义一致：只计数）。
func ensureWebhooksTenant(ctx context.Context, sdk webhookSDK, cfg *config.Config, log logx.Logger, targets []pollertask.Target, resolve tenantProfileResolve) ensureSummary {
	ctx, cancel := context.WithTimeout(ctx, ensureOverallTimeout)
	defer cancel()
	var (
		mu  sync.Mutex
		sum ensureSummary
	)
	// 并发上界：装配面提速（远端 ensure 往返百毫秒级）。占槽等待期间若预算
	// 耗尽，在飞仓的 per-repo ctx 随之取消并快速放槽，循环在下一迭代的
	// ctx.Err 检查处退出。
	var g errgroup.Group
	g.SetLimit(ensureConcurrencyLimit)
	for _, t := range targets {
		if ctx.Err() != nil {
			log.Warn("argus.webhook_ensure.budget_exhausted", "hint", "整体上界耗尽，剩余仓库跳过；poller 兜底不受影响")
			break
		}
		g.Go(func() error {
			ensureOneTarget(ctx, sdk, cfg, log, t, resolve, &mu, &sum)
			return nil
		})
	}
	_ = g.Wait()
	log.Info("argus.webhook_ensure.done", "created", sum.created, "updated", sum.updated,
		"unchanged", sum.unchanged, "conflict", sum.conflict, ensureOutcomeFailed, sum.failed)
	return sum
}

// ensureConcurrencyLimit 同时在飞的 ensure 数（远端 API 友好；装配提速为主）。
const ensureConcurrencyLimit = 4

// ensureOneTarget 单仓 ensure：跳过分支只留日志/指标；成功按 outcome 累加
// sum（并发安全：mu 由编排层传入）。
func ensureOneTarget(ctx context.Context, sdk webhookSDK, cfg *config.Config, log logx.Logger, t pollertask.Target, resolve tenantProfileResolve, mu *sync.Mutex, sum *ensureSummary) {
	p, err := sdk.Provider(t.Platform)
	if err != nil {
		log.Warn("argus.webhook_ensure.platform_unavailable", "platform", t.Platform, "error", err.Error())
		obs.IncrWebhookEnsure(ctx, ensureOutcomeFailed)
		mu.Lock()
		sum.failed++
		mu.Unlock()
		return
	}
	pc, _ := cfg.Platform(t.Platform) // 运行时读口径（RWMutex，热更新安全）
	if pc.Token == "" {
		log.Warn("argus.webhook_ensure.skipped", "platform", t.Platform,
			"repo", t.Owner+"/"+t.Repo, "reason", "平台未配 token")
		obs.IncrWebhookEnsure(ctx, "skipped")
		return
	}
	if pc.Secret == "" {
		log.Warn("argus.webhook_ensure.skipped", "platform", t.Platform,
			"repo", t.Owner+"/"+t.Repo,
			"reason", "平台未配 SECRET：入站签名校验 fail-closed，建了也会被本服务全拒")
		obs.IncrWebhookEnsure(ctx, "skipped")
		return
	}
	events := eventsFor(pc, t.Platform)
	if len(events) == 0 {
		log.Warn("argus.webhook_ensure.skipped", "platform", t.Platform,
			"repo", t.Owner+"/"+t.Repo,
			"reason", "无平台默认事件词表且未配 ARGUS_"+strings.ToUpper(t.Platform)+"_WEBHOOK_EVENTS")
		obs.IncrWebhookEnsure(ctx, "skipped")
		return
	}
	// #82：租户 webhook 目的地/密钥按归属解析——profile 配了
	// webhook_base_url/platforms[platform].secret 的租户用自己的回调基址
	// 与签名密钥（多租户不再互写覆盖同一组平台钩子）。
	secret, urlBase := pc.Secret, cfg.PublicURL
	if resolve != nil {
		if prof, _, mapped := resolve(t.Platform, t.Owner, t.Repo); mapped {
			if tpc, ok := prof.Platforms[t.Platform]; ok && tpc.Secret != "" {
				secret = tpc.Secret
			}
			if prof.WebhookBaseURL != "" {
				urlBase = prof.WebhookBaseURL
			}
		}
	}
	repoCtx, repoCancel := context.WithTimeout(ctx, ensurePerRepoTimeout)
	defer repoCancel()
	action, _, err := runtime.EnsureWebhook(repoCtx, p, provider.CreateWebhookOptions{
		Owner: t.Owner, Repo: t.Repo,
		URL:    urlBase + "/webhook/" + t.Platform,
		Secret: secret,
		Events: events,
		// secret 轮换收敛（gp#34 → v0.114.0 EnsureSecretAlwaysUpdate）：平台侧
		// secret write-only 不可比对，unchanged 时可能携旧 secret——匹配即重写，
		// 一次 ensure 往返内完成轮换收敛（v5.4.1 时代的手工 UpdateWebhook
		// workaround 已收编进上游，此处删除后置补写段）。
		EnsureSecretMode: provider.EnsureSecretAlwaysUpdate,
	})
	if err != nil {
		// v0.137 红利：Ensure 409=OutcomeConflict（唯一 outcome+err 分支），
		// 并发修改非故障——单独计数，不与 failed 混（IsConflict 判别上游哨兵）。
		if provider.IsConflict(err) {
			log.Warn("argus.webhook_ensure.conflict", "platform", t.Platform,
				"repo", t.Owner+"/"+t.Repo, "error", err.Error(),
				"hint", "并发修改（409），下次 ensure/poller 兜底收敛")
			obs.IncrWebhookEnsure(ctx, "conflict")
			mu.Lock()
			sum.conflict++
			mu.Unlock()
			return
		}
		log.Warn("argus.webhook_ensure.failed", "platform", t.Platform,
			"repo", t.Owner+"/"+t.Repo, "error", err.Error(), "hint", webhookEnsureFailureHint(err))
		obs.IncrWebhookEnsure(ctx, ensureOutcomeFailed)
		mu.Lock()
		sum.failed++
		mu.Unlock()
		return
	}
	mu.Lock()
	switch action {
	case runtime.EnsureCreated:
		sum.created++
		obs.IncrWebhookEnsure(ctx, "created")
	case runtime.EnsureUpdated:
		sum.updated++
		obs.IncrWebhookEnsure(ctx, "updated")
	default:
		sum.unchanged++
		obs.IncrWebhookEnsure(ctx, "unchanged")
	}
	mu.Unlock()
}

// webhookSDK ensure 通道消费的 SDK 面（*argusctx.SDKCtx 满足；收窄接口便于测试打桩）。
type webhookSDK interface {
	Provider(platform string) (provider.Provider, error)
}

// tenantResolver 由存储构建租户反查（#82；store nil = 全 default 形态）。
func tenantResolver(cfg *config.Config, store *storage.Store) tenantProfileResolve {
	if store == nil {
		return nil
	}
	return func(platform, owner, repo string) (config.TenantProfile, string, bool) {
		tid, mapped := store.ResolveTenantRepo(context.Background(), platform, owner, repo)
		if !mapped {
			return config.TenantProfile{}, "", false
		}
		return cfg.ProfileFor(tid), tid, true
	}
}

// webhookEnsureFailureHint 按失败形态给出可操作提示（404 已删 / 405 已迁移 /
// 其余临时故障）；避免「仓库已迁移」被笼统写成「poller 不受影响」而无人处理。
func webhookEnsureFailureHint(err error) string {
	switch {
	case argusctx.IsRepoMoved(err):
		return "仓库已改名/迁移（GitLab moved project，旧路径写 webhook 被拒）——请更新 ARGUS_POLL_REPOS/租户仓库坐标为平台当前路径；poller 兜底仍可用"
	case argusctx.IsRepoGone(err):
		return "仓库已删除/改名/无权（404）——poller 兜底不受影响；请从 ARGUS_POLL_REPOS 移除对应条目以消警"
	default:
		return "poller 兜底不受影响"
	}
}
