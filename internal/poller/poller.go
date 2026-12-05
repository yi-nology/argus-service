// Package poller 轮询兜底任务源（v3.0.1 试点改造）：
// 平台→Argus 入站不可达（NAT/VPN/egress 受限，真实试点环境实测如此）时，
// 以出站轮询发现 PR 的创建与 head 变化，落库为任务——与 webhook 任务同语义。
// 去重复用 CreateTaskForWebhook 的同 SHA 双查（last_head_sha + in-flight），天然幂等。
package poller

import (
	"context"
	"strings"
	"time"

	"github.com/yi-nology/go-git-platform/model"
	"github.com/yi-nology/go-git-platform/provider"

	"github.com/oekit/concurrency/async"
	"github.com/oekit/logx"

	oagentprogress "github.com/oagentkit/runtime/progress"
	"github.com/yi-nology/argus/internal/argusctx"
	"github.com/yi-nology/argus/internal/domain"
	"github.com/yi-nology/argus/internal/obs"
	"github.com/yi-nology/argus/internal/progress"
	"github.com/yi-nology/argus/internal/storage"
	"github.com/yi-nology/argus/internal/tenant"
)

// Target 一个被 watch 的仓库。
type Target struct {
	Platform string
	Owner    string
	Repo     string
}

// Poller 轮询器。
type Poller struct {
	SDK      *argusctx.SDKCtx
	Store    *storage.Store
	Targets  []Target
	Interval time.Duration
	// SkipDraft 与 webhook 路径的 ARGUS_SKIP_DRAFT 同源（main 装配时传 cfg.SkipDraft），
	// 两条任务源对 draft 的行为保持一致。
	SkipDraft bool
	Log       logx.Logger
	Bus       *oagentprogress.Bus[progress.Event] // task.created 事件（SSE；nil 安全）
	// IsLeader 选主门控（多副本部署：worker.LeaderElector.IsLeader 注入；
	// nil = 单实例语义恒为 leader）。非 leader 的 tick 直接跳过——轮询任务源
	// 本身幂等（同 SHA 双查），双跑无害只浪费，收敛为单份省 API 配额。
	IsLeader func() bool
	// Allowed 租户平台准入判定（v9.7.0；nil = 不拦，兼容旧测试/嵌入形态）。
	// 每仓按 tenant_repos 反查租户后调用；false 的仓整轮跳过（含 API 调用）。
	Allowed func(ctx context.Context, platform string) bool
	// DynamicTargets 动态仓库清单（来自管理面 tenant_repos），每轮与静态 Targets 去重合并。
	DynamicTargets func(ctx context.Context) []Target
	// MaxPages 每仓单轮最大分页数（每页 30 条；<=0 默认 5 页 = 150 个 open PR）。
	MaxPages int
	// Now 时钟源（nil 用 time.Now，供单测确定性验证冷却窗）。
	// @seam: no-reentry no-blocking panic-caller
	Now func() time.Time

	// missStreak 已删仓库三振跳过（连续 3 次 404 后进入 1h 冷却窗，冷却期内真正跳过
	// ListCRs 调用，到期自动探活 1 次以支持仓库恢复自愈）。pollOnce 单协程串行，无锁。
	missStreak map[string]*repoMiss
}

const (
	defaultPollerMaxPages = 5
	pollerMissCooldown    = time.Hour
)

// repoMiss 单仓 404 连续计数与冷却窗。
type repoMiss struct {
	n           int
	warned      bool
	pausedUntil time.Time
}

func (p *Poller) now() time.Time {
	if p.Now != nil {
		return p.Now()
	}
	return time.Now()
}

func (p *Poller) maxPages() int {
	if p.MaxPages > 0 {
		return p.MaxPages
	}
	return defaultPollerMaxPages
}

func (p *Poller) effectiveTargets(ctx context.Context) []Target {
	seen := make(map[string]struct{}, len(p.Targets))
	out := make([]Target, 0, len(p.Targets))
	add := func(t Target) {
		if t.Platform == "" || t.Owner == "" || t.Repo == "" {
			return
		}
		k := strings.ToLower(t.Platform) + ":" + t.Owner + "/" + t.Repo
		if _, ok := seen[k]; ok {
			return
		}
		seen[k] = struct{}{}
		t.Platform = strings.ToLower(t.Platform)
		out = append(out, t)
	}
	for _, t := range p.Targets {
		add(t)
	}
	if p.DynamicTargets != nil {
		for _, t := range p.DynamicTargets(ctx) {
			add(t)
		}
	}
	return out
}

// ParseTargets 解析 "platform:owner/repo" 列表（逗号分隔）；非法项跳过并记入错误。
func ParseTargets(raw string) ([]Target, []string) {
	var targets []Target
	var errs []string
	for _, item := range strings.Split(raw, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		platform, rest, ok := strings.Cut(item, ":")
		if !ok {
			errs = append(errs, item)
			continue
		}
		owner, repo, ok := strings.Cut(rest, "/")
		if !ok || owner == "" || repo == "" {
			errs = append(errs, item)
			continue
		}
		targets = append(targets, Target{
			Platform: strings.ToLower(strings.TrimSpace(platform)),
			Owner:    strings.TrimSpace(owner),
			Repo:     strings.TrimSpace(repo),
		})
	}
	return targets, errs
}

// Start 启动轮询循环；ctx 取消时退出。
func (p *Poller) Start(ctx context.Context) {
	async.GoSafe(func() {
		ticker := time.NewTicker(p.Interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if p.IsLeader != nil && !p.IsLeader() {
					continue // 非 leader 实例：跳过本轮（选主器日志已记录角色）
				}
				p.pollOnce(ctx)
			}
		}
	})
	p.Log.Info("argus.poller.started",
		"interval", p.Interval.String(),
		"repos", len(p.Targets),
		"hint", "轮询兜底：平台入站 webhook 不可达时的任务来源")
}

func (p *Poller) pollOnce(ctx context.Context) {
	now := p.now()
	maxPages := p.maxPages()
	for _, t := range p.effectiveTargets(ctx) {
		select {
		case <-ctx.Done():
			return
		default:
		}
		missKey := t.Platform + ":" + t.Owner + "/" + t.Repo
		if st := p.missStreak[missKey]; st != nil && st.n >= 3 && now.Before(st.pausedUntil) {
			continue // 三振冷却期内真正跳过该仓，不再发 404 HTTP 请求
		}
		// v9.7.0：按 tenant_repos 反查归属租户（无映射 = default），后续 API/
		// 建任务一律带租户 ctx——既修 poller 任务租户归属，也让准入按租户判定。
		tid, _ := p.Store.ResolveTenantRepo(ctx, t.Platform, t.Owner, t.Repo)
		ctxT := tenant.NewContext(ctx, tid)
		if p.Allowed != nil && !p.Allowed(ctxT, t.Platform) {
			p.Log.Info("argus.poller.platform_disabled_for_tenant",
				"platform", t.Platform, "tenant", tid, "repo", t.Owner+"/"+t.Repo)
			continue
		}
		var prs []*model.ChangeRequest
		pagingTruncated := false
		for page := 1; page <= maxPages; page++ {
			pagePrs, _, err := p.SDK.ListCRs(ctxT, t.Platform, provider.ListCROptions{
				Owner: t.Owner, Repo: t.Repo, State: model.CRStateOpened,
				Page: page, PerPage: 30,
			})
			if err != nil {
				key := t.Owner + "/" + t.Repo
				if argusctx.IsRepoGone(err) {
					if p.missStreak == nil {
						p.missStreak = map[string]*repoMiss{}
					}
					st := p.missStreak[missKey]
					if st == nil {
						st = &repoMiss{}
						p.missStreak[missKey] = st
					}
					st.n++
					if st.n >= 3 {
						st.pausedUntil = now.Add(pollerMissCooldown)
						if !st.warned {
							p.Log.Warn("argus.poller.repo_dropped", "repo", key,
								"cooldown", pollerMissCooldown.String(),
								"hint", "连续 3 次 404（仓库已删除/改名/无权）——已暂停轮询该仓 1h（到期自动探活）；请从配置移除无效仓库")
							obs.IncrPollerFailure(ctx, "repo_missing")
							st.warned = true
						}
						prs = nil
						break
					}
					obs.IncrPollerFailure(ctx, "list_failed")
					p.Log.Warn("argus.poller.list_failed",
						"repo", key, "error", err.Error(),
						"streak", st.n, "hint", "连续 3 次 404 将暂停该仓轮询")
				} else {
					obs.IncrPollerFailure(ctx, "list_failed")
					p.Log.Warn("argus.poller.list_failed",
						"repo", key, "error", err.Error())
				}
				prs = nil
				break
			}
			// 成功即复位该仓 404 计数（仓库恢复/配置修正后自动续跑）。
			if p.missStreak != nil {
				if st, ok := p.missStreak[missKey]; ok && st.n > 0 {
					delete(p.missStreak, missKey)
				}
			}
			prs = append(prs, pagePrs...)
			if len(pagePrs) < 30 {
				break
			}
			if page == maxPages {
				pagingTruncated = true
			}
		}
		if pagingTruncated {
			obs.IncrPollerFailure(ctx, "page_truncated")
			p.Log.Warn("argus.poller.paging_truncated", "repo", t.Owner+"/"+t.Repo,
				"limit", maxPages*30, "hint", "open PR 超过轮询分页上限，超出部分不被发现；如需覆盖请调大 MaxPages")
		}
		for _, cr := range prs {
			// 防线：平台 state 过滤失灵时（实测 Forgejo 曾因 state=opened 被忽略而
			// 返回全部 PR）非 open 的 CR 一律不建任务，避免已关闭 PR 被重新审查。
			if cr.State != model.CRStateOpened {
				continue
			}
			if cr.Draft && p.SkipDraft { // 与 webhook 路径的 §5.1 规则 3 同源配置
				continue
			}
			if cr.HeadSHA == "" {
				// 不静默：head 空的任务无法去重也无法执行，此前直接 continue
				// 会让 GitCode 等适配器漏映射 HeadSHA 的平台「轮询永不建任务」
				// 且零日志零指标（2026-12-05 审计）。SDK 侧已对 gitcode 回填，
				// 走到这里说明回填也失败——必须可观测。
				obs.IncrPollerFailure(ctx, "head_sha_empty")
				p.Log.Warn("argus.poller.head_sha_empty", "platform", t.Platform,
					"repo", t.Owner+"/"+t.Repo, "number", cr.Number,
					"hint", "平台适配器未返回 head SHA 且回填失败：该 PR 不会被轮询发现")
				continue
			}
			task := storage.NewTask(domain.TaskKindRequirementCompliance, t.Platform, t.Owner, t.Repo, cr.Number)
			task.HeadSHA = cr.HeadSHA
			// 轮询来源无事件类型（零值即通过触发器 Events 条件）。
			dupReason, _, err := p.Store.CreateTaskForWebhook(ctxT, task)
			if err != nil {
				obs.IncrPollerFailure(ctx, "task_create_failed")
				p.Log.Warn("argus.poller.task_create_failed", "error", err.Error())
				continue
			}
			if dupReason != "" {
				continue // 同 SHA 已审查或审查中：幂等跳过
			}
			p.Log.Info("argus.poller.task_created",
				"pr", t.Owner+"/"+t.Repo+"#"+cr.Number, "head", cr.HeadSHA, "task", task.ID)
			p.publishCreated(task)
		}
	}
}

// publishCreated 广播 task.created（nil Bus 安全；与 service.publishCreated
// 同一事件契约，此前内联手写同一段）。
func (p *Poller) publishCreated(t *storage.Task) {
	if p.Bus == nil || t == nil {
		return
	}
	ev := progress.Event{
		Type: progress.EventTaskCreated, TaskID: t.ID, Tenant: t.TenantID, Platform: t.Platform,
		Owner: t.Owner, Repo: t.Repo, Number: t.Number,
	}
	ev.ID = progress.NewEventID()
	p.Bus.Publish(ev)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := p.Store.AppendOutboxEvent(ctx, ev); err != nil {
		obs.IncrEventDropped(ctx, "outbox_failed")
	}
}
