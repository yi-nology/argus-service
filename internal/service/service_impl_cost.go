// service_impl_cost.go —— UsageCost 的包级实现（数据装配 + 行过滤 + 维度聚合）。

package service

import (
	"context"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/yi-nology/argus/internal/storage"
)

// usageCost 的包级实现。
func usageCost(s *Service, ctx context.Context, month string) (map[string]any, int) {
	since, until, label, err := costMonthWindow(month)
	if err != nil {
		return map[string]any{"error": "month 格式应为 YYYY-MM"}, http.StatusBadRequest
	}
	now := time.Now()
	snap, err := s.Store.CostLedgerSnapshot(ctx, since, until, now)
	if err != nil {
		if s.log() != nil {
			s.log().Warn("argus.api.cost_snapshot_failed", "error", err.Error())
		}
		return map[string]any{"error": "成本与配额查询失败"}, http.StatusInternalServerError
	}
	filter := s.AuthorizeRowFilter(ctx)
	if filter != nil {
		authzDeniedMetric(ctx, "/usage/cost")
	}
	allowed := func(platform, owner, repo string) bool {
		return filter == nil || filter(platform, owner, repo)
	}

	// 按任务聚合三账原始行（同一任务的三账合并，便于按冻结计划归因）。
	attrs := make(map[string]*storage.Task, len(snap.TaskAttrs))
	for i := range snap.TaskAttrs {
		attrs[snap.TaskAttrs[i].ID] = &snap.TaskAttrs[i]
	}
	ledgers := map[string]*costTaskLedger{}
	get := func(taskID, platform, owner, repo string) *costTaskLedger {
		l := ledgers[taskID]
		if l == nil {
			l = &costTaskLedger{taskID: taskID, platform: platform, owner: owner, repo: repo}
			ledgers[taskID] = l
		}
		return l
	}
	for i := range snap.DoneTasks {
		tk := &snap.DoneTasks[i]
		if !allowed(tk.Platform, tk.Owner, tk.Repo) {
			continue
		}
		l := get(tk.ID, tk.Platform, tk.Owner, tk.Repo)
		l.quotaTokens += int64(tk.TokensUsed)
		l.doneTasks++
		l.inWindow = true
		if attrs[tk.ID] == nil {
			attrs[tk.ID] = tk
		}
	}
	for i := range snap.UsageByTask {
		u := &snap.UsageByTask[i]
		if !allowed(u.Platform, u.Owner, u.Repo) {
			continue
		}
		l := get(u.TaskID, u.Platform, u.Owner, u.Repo)
		l.realTokens += u.Tokens
		l.costUSD += u.CostUSD
		l.calls += u.Calls
		l.inWindow = true
	}
	for i := range snap.ReservedByTask {
		r := &snap.ReservedByTask[i]
		if !allowed(r.Platform, r.Owner, r.Repo) {
			continue
		}
		l := get(r.TaskID, r.Platform, r.Owner, r.Repo)
		l.reservedTokens += r.Tokens
	}

	agg := newCostAggregator(attrs)
	for _, l := range ledgers {
		if l.quotaTokens == 0 && l.realTokens == 0 && l.reservedTokens == 0 &&
			l.costUSD == 0 && l.calls == 0 && l.doneTasks == 0 {
			continue
		}
		agg.addLedger(l)
	}

	repos := agg.sortedRepos()
	// 仓库行预算与顶层同源（此前 quota_budget/real_budget 字段声明但恒 0，
	// 调用方会把 0 误读成「未设预算」）。
	for i := range repos {
		repos[i].QuotaBudget = s.Cfg.RepoMonthlyTokenBudget
		repos[i].RealBudget = s.Cfg.RealTokenBudget
	}
	bots := agg.sortedBots()
	steps := agg.sortedSteps()
	var quotaTotal, realTotal, reservedTotal, callsTotal int64
	var costTotal float64
	for i := range repos {
		quotaTotal += repos[i].QuotaTokens
		realTotal += repos[i].RealTokens
		reservedTotal += repos[i].ReservedTokens
		callsTotal += repos[i].Calls
		costTotal += repos[i].CostUSD
	}
	return map[string]any{
		"month":          label,
		"quota_budget":   s.Cfg.RepoMonthlyTokenBudget,
		"real_budget":    s.Cfg.RealTokenBudget,
		"quota_total":    quotaTotal,
		"real_total":     realTotal,
		"reserved_total": reservedTotal,
		"cost_usd":       costTotal,
		"calls":          callsTotal,
		"repos":          repos,
		"bots":           bots,
		"workflow_steps": steps,
	}, http.StatusOK
}

// costTaskLedger 单任务三账聚合（归因输入）。
type costTaskLedger struct {
	taskID         string
	platform       string
	owner          string
	repo           string
	quotaTokens    int64
	realTokens     int64
	reservedTokens int64
	costUSD        float64
	calls          int64
	doneTasks      int64
	// inWindow 任务是否在本月窗口内有配额/实销事实（步骤执行统计只按月窗口计，
	// 活跃预留虽为当前态但不应把在途任务的步骤统计带进历史月份）。
	inWindow bool
}

// costMonthWindow 解析 month=YYYY-MM（缺省当前月）→ [since, until) 与标签。
func costMonthWindow(month string) (time.Time, time.Time, string, error) {
	now := time.Now()
	month = strings.TrimSpace(month)
	if month == "" {
		month = now.Format("2006-01")
	}
	since, err := time.ParseInLocation("2006-01", month, now.Location())
	if err != nil {
		return time.Time{}, time.Time{}, "", err
	}
	return since, since.AddDate(0, 1, 0), since.Format("2006-01"), nil
}

// costAggregator 仓库/Bot/步骤三维聚合器。
type costAggregator struct {
	attrs     map[string]*storage.Task
	repos     map[string]*CostRepoRow
	bots      map[string]*CostBotRow
	steps     map[string]*CostStepRow
	stepOrder []string
}

func newCostAggregator(attrs map[string]*storage.Task) *costAggregator {
	return &costAggregator{
		attrs: attrs,
		repos: map[string]*CostRepoRow{},
		bots:  map[string]*CostBotRow{},
		steps: map[string]*CostStepRow{},
	}
}

func repoKey(platform, owner, repo string) string {
	return platform + "\x00" + owner + "\x00" + repo
}

// addLedger 把单任务三账写入仓库行并按冻结计划归因到 Bot/步骤。
func (a *costAggregator) addLedger(l *costTaskLedger) {
	rk := repoKey(l.platform, l.owner, l.repo)
	repo := a.repos[rk]
	if repo == nil {
		repo = &CostRepoRow{Platform: l.platform, Owner: l.owner, Repo: l.repo}
		a.repos[rk] = repo
	}
	repo.Tasks += l.doneTasks
	repo.QuotaTokens += l.quotaTokens
	repo.RealTokens += l.realTokens
	repo.ReservedTokens += l.reservedTokens
	repo.CostUSD += l.costUSD
	repo.Calls += l.calls
	a.attribute(l)
}

func (a *costAggregator) botRow(slug string) *CostBotRow {
	row := a.bots[slug]
	if row == nil {
		row = &CostBotRow{Slug: slug}
		a.bots[slug] = row
	}
	return row
}

func (a *costAggregator) stepRow(plan costTaskAttribution, st costStepPlan) *CostStepRow {
	key := plan.workflow + "\x00" + strconvItoa(plan.version) + "\x00" + st.Step + "\x00" + st.Bot
	row := a.steps[key]
	if row == nil {
		row = &CostStepRow{
			Workflow: plan.workflow, WorkflowVer: plan.version, Step: st.Step, Bot: st.Bot,
		}
		a.steps[key] = row
		a.stepOrder = append(a.stepOrder, key)
	}
	return row
}

// attribute 把任务级三账按冻结计划快照归因到 Bot 与工作流步骤（合计恒等）。
func (a *costAggregator) attribute(l *costTaskLedger) {
	plan := resolveCostAttribution(a.attrs[l.taskID])
	if len(plan.steps) > 0 {
		a.attributeToSteps(l, plan)
		return
	}
	// 非工作流：delegated / bots 列表（多 Bot 等权分摊；无身份归入未归因桶）。
	bots := plan.bots
	if len(bots) == 0 {
		bots = []string{""}
	}
	weights := make([]float64, len(bots))
	for i := range weights {
		weights[i] = 1
	}
	quota := allocateInt64(l.quotaTokens, weights)
	real := allocateInt64(l.realTokens, weights)
	reserved := allocateInt64(l.reservedTokens, weights)
	calls := allocateInt64(l.calls, weights)
	cost := allocateFloat(l.costUSD, weights)
	for i, slug := range bots {
		b := a.botRow(slug)
		b.Tasks++
		b.QuotaTokens += quota[i]
		b.RealTokens += real[i]
		b.ReservedTokens += reserved[i]
		b.Calls += calls[i]
		b.CostUSD += cost[i]
	}
}

func (a *costAggregator) attributeToSteps(l *costTaskLedger, plan costTaskAttribution) {
	// 先落步骤执行统计（含 skipped：runs/状态计数完整）。
	for _, st := range plan.steps {
		row := a.stepRow(plan, st)
		if st.FromResult && l.inWindow {
			row.Runs++
			switch strings.ToLower(st.Status) {
			case "completed":
				row.Completed++
			case "skipped":
				row.Skipped++
			case "":
			default:
				row.Failed++
			}
			row.DurationMS += st.DurationMS
			row.StepTokensUsed += st.TokensUsed
			row.StepCostUSD += st.CostUSD
		}
	}
	// 分摊集：有状态时跳过 skipped 步骤（未执行不占预算）；全跳过/无状态退全量。
	allocIdx := make([]int, 0, len(plan.steps))
	for i, st := range plan.steps {
		if st.FromResult && strings.EqualFold(st.Status, "skipped") {
			continue
		}
		allocIdx = append(allocIdx, i)
	}
	if len(allocIdx) == 0 {
		for i := range plan.steps {
			allocIdx = append(allocIdx, i)
		}
	}
	weights := stepAllocWeights(plan.steps, allocIdx)
	if len(weights) == 0 {
		weights = make([]float64, len(allocIdx))
		for i := range weights {
			weights[i] = 1
		}
	}
	quota := allocateInt64(l.quotaTokens, weights)
	real := allocateInt64(l.realTokens, weights)
	reserved := allocateInt64(l.reservedTokens, weights)
	calls := allocateInt64(l.calls, weights)
	cost := allocateFloat(l.costUSD, weights)
	botSeen := map[string]bool{}
	for j, si := range allocIdx {
		st := plan.steps[si]
		row := a.stepRow(plan, st)
		row.QuotaTokens += quota[j]
		row.RealTokens += real[j]
		row.ReservedTokens += reserved[j]
		row.Calls += calls[j]
		b := a.botRow(st.Bot)
		b.QuotaTokens += quota[j]
		b.RealTokens += real[j]
		b.ReservedTokens += reserved[j]
		b.Calls += calls[j]
		b.CostUSD += cost[j]
		if !botSeen[st.Bot] {
			botSeen[st.Bot] = true
			b.Tasks++
		}
	}
}

func (a *costAggregator) sortedRepos() []CostRepoRow {
	out := make([]CostRepoRow, 0, len(a.repos))
	for _, r := range a.repos {
		out = append(out, *r)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].QuotaTokens != out[j].QuotaTokens {
			return out[i].QuotaTokens > out[j].QuotaTokens
		}
		if out[i].RealTokens != out[j].RealTokens {
			return out[i].RealTokens > out[j].RealTokens
		}
		return repoKey(out[i].Platform, out[i].Owner, out[i].Repo) <
			repoKey(out[j].Platform, out[j].Owner, out[j].Repo)
	})
	return out
}

func (a *costAggregator) sortedBots() []CostBotRow {
	out := make([]CostBotRow, 0, len(a.bots))
	for _, b := range a.bots {
		out = append(out, *b)
	}
	sort.Slice(out, func(i, j int) bool {
		if (out[i].Slug == "") != (out[j].Slug == "") {
			return out[i].Slug != "" // 未归因桶排最后
		}
		if out[i].RealTokens != out[j].RealTokens {
			return out[i].RealTokens > out[j].RealTokens
		}
		if out[i].QuotaTokens != out[j].QuotaTokens {
			return out[i].QuotaTokens > out[j].QuotaTokens
		}
		return out[i].Slug < out[j].Slug
	})
	return out
}

func (a *costAggregator) sortedSteps() []CostStepRow {
	out := make([]CostStepRow, 0, len(a.steps))
	for _, k := range a.stepOrder {
		out = append(out, *a.steps[k])
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Workflow != out[j].Workflow {
			return out[i].Workflow < out[j].Workflow
		}
		if out[i].WorkflowVer != out[j].WorkflowVer {
			return out[i].WorkflowVer > out[j].WorkflowVer
		}
		if out[i].Step != out[j].Step {
			return out[i].Step < out[j].Step
		}
		return out[i].Bot < out[j].Bot
	})
	return out
}
