package bootstrap

import (
	"context"
	"os"
	"time"

	oagentworker "github.com/oagentkit/queue/worker"
	oekitbootstrap "github.com/oekit/bootstrap"

	"github.com/oekit/concurrency/async"
	"github.com/oekit/concurrency/timertask/local"
	"github.com/oekit/logx"
	"github.com/yi-nology/argus/internal/config"
	"github.com/yi-nology/argus/internal/health"
	"github.com/yi-nology/argus/internal/memorykernel"
	"github.com/yi-nology/argus/internal/pollertask"
	"github.com/yi-nology/argus/internal/storage"
	"github.com/yi-nology/argus/internal/tenant"
)

// startMemKernelGCTicker 评审记忆内核生命周期（v3.153.0）：原始事件按龄回收
// （缺省 30 天，与 memory CLI gc 缺省同档）。命名空间与 dream 供给面同源——
// _org + ListPatternRepos 派生的仓桶；dream 不管的库内核不攒。
// 仅内核开启时挂载；单库故障只告警不阻断（运维面）。
func startMemKernelGCTicker(wm *oekitbootstrap.WorkerManager, store *storage.Store,
	sys *System, log logx.Logger, instanceID string) {
	if sys.MemKernel == nil {
		return
	}
	addTicker(wm, log, "memory-kernel-gc", 24*time.Hour, func(ctx context.Context) {
		runOnceUnderLease(ctx, store, "github.com/yi-nology/argus/ticker/kernel-gc", instanceID, dreamLeaseTTL, func(c context.Context) {
			before := time.Now().Add(-30 * 24 * time.Hour)
			nss := []string{string(memorykernel.OrgNamespaceOf(tenant.FromContext(ctx)))}
			if repos, err := store.ListPatternRepos(c); err == nil {
				for _, r := range repos {
					nss = append(nss, string(memorykernel.NamespaceOf(
						memorykernel.Ref{Platform: r.Platform, Owner: r.Owner, Repo: r.Repo})))
				}
			}
			total := 0
			for _, ns := range nss {
				n, err := sys.MemKernel.GC(c, ns, before)
				if err != nil {
					log.Warn("argus.memorykernel.gc_failed", "ns", ns, "error", err.Error())
					continue
				}
				total += n
			}
			if total > 0 {
				log.Info("argus.memorykernel.gc_done", "namespaces", len(nss), "raw_deleted", total)
			}
		})
	})
	log.Info("argus.memorykernel.gc_enabled", "interval", "24h", "raw_max_age", "720h")
}

// startHealthReportTicker 审查健康报告（v3.11.0，G5）：周期聚合学习环状态，
// IM 推送给人看。噪声处置建议（人工门控）+ guidelines 增量建议（建议文本，
// 绝不自动改仓库文件）。
func startHealthReportTicker(wm *oekitbootstrap.WorkerManager, store *storage.Store,
	sys *System, cfg *config.Config, log logx.Logger, instanceID string) {
	if cfg.HealthReportInterval <= 0 {
		return
	}
	hr := &health.Runner{
		Store:  store,
		Notify: sys.Notify, // nil 安全：NotifyRaw 空实现仅日志
		Cfg: health.Config{
			Learning: cfg.LearningConfig(),
			TopN:     cfg.RegretInjectTopN,
		},
		Log: log,
	}
	addTicker(wm, log, "health-report", cfg.HealthReportInterval, func(ctx context.Context) {
		runOnceUnderLease(ctx, store, "github.com/yi-nology/argus/ticker/health-report", instanceID, dreamLeaseTTL, func(c context.Context) {
			// 周期健康报告覆盖全租户（API 读面在 health.Build 内按调用租户收口）。
			if err := hr.RunOnce(tenant.WithoutScope(c)); err != nil {
				log.Warn("argus.health.report_failed", "error", err.Error())
			}
		})
	})
	log.Info("argus.health.enabled", "interval", cfg.HealthReportInterval.String())
}

// resolvePollTargets 任务源仓库清单（轮询与 webhook ensure 共用一次解析）。
func resolvePollTargets(cfg *config.Config, log logx.Logger) []pollertask.Target {
	if cfg.PollRepos == "" {
		return nil
	}
	targets, bad := pollertask.ParseTargets(cfg.PollRepos)
	for _, b := range bad {
		log.Warn("argus.poller.bad_target", "item", b, "format", "platform:owner/repo")
	}
	return targets
}

// ensureWebhooksAtStartup webhook 启动期幂等确保（v5.4.1，opt-in）：挂入 WorkerManager
// 异步运行、不延迟就绪且随生命周期 ctx 优雅退出，失败只告警——webhook 是主任务源，
// poller 兜底仍在。secret 每次启动重断言（平台侧 write-only 不可比对，轮换自愈靠这里）。
func ensureWebhooksAtStartup(ctx context.Context, wm *oekitbootstrap.WorkerManager, store *storage.Store,
	sys *System, cfg *config.Config, log logx.Logger, instanceID string, targets []pollertask.Target) {
	if !cfg.EnsureWebhook {
		return
	}
	if cfg.PublicURL == "" {
		log.Warn("argus.webhook_ensure.disabled", "reason", "ARGUS_ENSURE_WEBHOOK=1 但 ARGUS_PUBLIC_URL 未配置")
		return
	}
	if len(targets) == 0 {
		return
	}
	run := func(c context.Context) {
		runWebhookEnsureLeased(c, store, sys, cfg, log, instanceID, targets)
	}
	if wm != nil {
		if err := wm.AddOnce("webhook-ensure-startup", run); err == nil {
			return
		} else {
			log.Warn("argus.webhook_ensure.register_failed", "error", err.Error())
		}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	async.GoSafeLabeled("argus.webhook.ensure_startup", func() { run(ctx) })
}

// runWebhookEnsureLeased webhook 巡检（启动期与 timertask 周期 cron 共用）：
// 多副本单飞租约下跑 ensureWebhooksTenant（v5.4.8）——多副本同启/同 tick 时
// 只有一个实例刷 48+ 仓 hook API（幂等但翻倍浪费，并发 PUT 同仓 hook 有平台
// 侧竞态面）。拿不到 = 他副本正在 ensure：本次跳过（secret 轮换自愈由持租约
// 侧或下一周期覆盖）。锁面故障照常跑（幂等）。优先使用实例 ID，空时退回 hostname；
// ttl 与整体上界同量级。
func runWebhookEnsureLeased(ctx context.Context, store *storage.Store, sys *System, cfg *config.Config,
	log logx.Logger, instanceID string, targets []pollertask.Target) {
	if ctx == nil {
		ctx = context.Background()
	}
	holder := instanceID
	if holder == "" {
		holder, _ = os.Hostname()
	}
	ok, lerr := store.TryAcquire(ctx, webhookEnsureLeaseKey, holder, ensureLeaseTTL)
	if lerr != nil {
		log.Warn("argus.webhook_ensure.lease_failed", "error", lerr.Error(), "hint", "锁面故障照常跑（幂等）")
		ensureWebhooksTenant(ctx, sys.SDK, cfg, log, targets, tenantResolver(cfg, sys.Store))
		return
	}
	if !ok {
		log.Info("argus.webhook_ensure.skipped_lease", "holder_hint", "他副本持有 ensure 租约，本次跳过")
		return
	}
	defer releaseLease(store, ctx, webhookEnsureLeaseKey, holder)
	ensureWebhooksTenant(ctx, sys.SDK, cfg, log, targets, tenantResolver(cfg, sys.Store))
}

// startPollTask 轮询兜底任务源（Phase 1：timertask local cron 调度面）。
// 合并静态 ARGUS_POLL_REPOS 与管理面动态登记的 tenant_repos 清单；
// POLL_INTERVAL<=0 总闸 = 调度器不创建不启动（等价旧实现不拉 ticker）。
func startPollTask(ctx context.Context, sys *System, store *storage.Store, cfg *config.Config,
	targets []pollertask.Target, log logx.Logger, pollElector *oagentworker.LeaderElector) {
	if cfg.PollInterval <= 0 {
		return
	}
	sched, err := local.New(local.Config{})
	if err != nil {
		log.Warn("argus.polltask.scheduler_init_failed", "error", err.Error())
		return
	}
	pt := &pollertask.Runner{
		SDK: sys.SDK, Store: store, Targets: targets,
		SkipDraft: cfg.SkipDraft, Log: log, Bus: sys.Bus,
		IsLeader: pollElector.IsLeader,
		DynamicTargets: func(c context.Context) []pollertask.Target {
			rows, err := store.ListTenantRepos(c)
			if err != nil {
				return nil
			}
			out := make([]pollertask.Target, 0, len(rows))
			for _, r := range rows {
				out = append(out, pollertask.Target{Platform: r.Platform, Owner: r.Owner, Repo: r.Repo})
			}
			return out
		},
	}
	if sys.Service != nil {
		pt.Allowed = sys.Service.PlatformAllowedForTenant
	}
	if err := pt.Register(sched, cfg.PollInterval); err != nil {
		log.Warn("argus.polltask.schedule_failed", "error", err.Error())
		return
	}
	// webhook ensure 巡检并入同一调度面（设计稿 §2.2）：仅轮询形态环境（调度器
	// 启动时）生效——webhook 直连环境（POLL_INTERVAL=0）保持启动期一次性 ensure
	// 不变，不给 48+ 仓增加无谓 API 往返。
	if cfg.EnsureWebhook && cfg.PublicURL != "" && len(targets) > 0 {
		if err := sched.Schedule("@every "+webhookEnsureSweepInterval.String(), func(c context.Context, _ time.Time) error {
			runWebhookEnsureLeased(c, store, sys, cfg, log, "", targets)
			return nil
		}); err != nil {
			log.Warn("argus.polltask.ensure_schedule_failed", "error", err.Error())
		}
	}
	async.GoSafeLabeled("argus.polltask.scheduler", func() { _ = sched.Start(ctx) })
	log.Info("argus.polltask.started",
		"interval", cfg.PollInterval.String(),
		"repos", len(targets),
		"hint", "轮询兜底（timertask local cron）：平台入站 webhook 不可达时的任务来源")
}
