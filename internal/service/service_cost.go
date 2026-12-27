// service_cost.go —— 成本与配额视图读面（#354，V12 余项）：GET /usage/cost。
//
// 维度：按仓库 / Bot / 工作流步骤展示成本与预算占用，三账口径与既有预算面
// 完全一致（不另造账）：
//   - 配额账（quota）= 窗口内 done 任务 tokens_used（同 RepoMonthlyTokens / UsageMonthly.total）
//   - 实销账（real） = 窗口内 usage_events 逐调用实销（同 UsageMonthly.real_total）
//   - 活跃预留（reserved）= 当前有效 budget_reservations（同 UsageMonthly.reserved_total）
//   - 成本（cost_usd）= usage_events.estimated_cost（逐调用成本估算）
//
// 归因：
//   - Bot：按任务 artifacts 冻结计划快照（delegated / bots / workflow steps）归属；
//     工作流多 Bot 任务按步骤 wf_step 成本权重（无成本时步骤 tokens，再退等权）
//     分摊任务级三账，分摊合计与仓库/总量严格恒等。
//   - 工作流步骤：result_json.workflow.steps 的 wf_step 成本归因（CostUSD/
//     TokensUsed/状态/耗时）+ 同权重分摊的任务级三账占用。
//   - 无冻结 Bot 身份的存量任务归入 slug="" 的「未归因」桶，保证维度合计守恒。
//
// 鉴权：read 档（requiredScope GET 默认）；租户由 GORM 回调注入；仓库维度走
// AuthorizeRowFilter 行过滤（与 /usage/monthly 同门）。月参数 month=YYYY-MM
// 可选，缺省当前月；非法返回 400。
package service

import "context"

// CostRepoRow 仓库维度成本与配额行（三账 + 预算水位原始值）。
type CostRepoRow struct {
	Platform       string  `json:"platform"`
	Owner          string  `json:"owner"`
	Repo           string  `json:"repo"`
	Tasks          int64   `json:"tasks"`
	QuotaTokens    int64   `json:"quota_tokens"`
	RealTokens     int64   `json:"real_tokens"`
	ReservedTokens int64   `json:"reserved_tokens"`
	CostUSD        float64 `json:"cost_usd"`
	Calls          int64   `json:"calls"`
	QuotaBudget    int     `json:"quota_budget"`
	RealBudget     int     `json:"real_budget"`
}

// CostBotRow Bot 维度成本与配额行（多 Bot 任务按 wf_step 成本权重分摊三账）。
type CostBotRow struct {
	Slug           string  `json:"slug"`
	Tasks          int64   `json:"tasks"`
	QuotaTokens    int64   `json:"quota_tokens"`
	RealTokens     int64   `json:"real_tokens"`
	ReservedTokens int64   `json:"reserved_tokens"`
	CostUSD        float64 `json:"cost_usd"`
	Calls          int64   `json:"calls"`
}

// CostStepRow 工作流步骤维度成本与配额行（wf_step 成本归因 + 三账分摊）。
type CostStepRow struct {
	Workflow       string  `json:"workflow"`
	WorkflowVer    int     `json:"workflow_version"`
	Step           string  `json:"step"`
	Bot            string  `json:"bot"`
	Runs           int64   `json:"runs"`
	Completed      int64   `json:"completed"`
	Failed         int64   `json:"failed"`
	Skipped        int64   `json:"skipped"`
	DurationMS     int64   `json:"duration_ms"`
	StepTokensUsed int64   `json:"step_tokens_used"`
	StepCostUSD    float64 `json:"step_cost_usd"`
	QuotaTokens    int64   `json:"quota_tokens"`
	RealTokens     int64   `json:"real_tokens"`
	ReservedTokens int64   `json:"reserved_tokens"`
	Calls          int64   `json:"calls"`
}

// UsageCost 成本与配额视图（GET /usage/cost；read 档 + 仓库行过滤）。
func (s *Service) UsageCost(ctx context.Context, month string) (map[string]any, int) {
	return usageCost(s, ctx, month)
}
