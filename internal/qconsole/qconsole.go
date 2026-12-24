// Package qconsole 审查质量控制台（P3-02，#27）：误报反馈/插件表现/质量趋势/
// Token 消费/任务失败原因的只读聚合与输出形态（静态页 + CLI 文本）。
//
// 数据纪律（issue #27 验收口径）：全部来自既有 API 聚合面——/stats/overview、
// /usage/monthly、/metrics（obs 计数器）、P2-02 评测基线报告文件——无新表、
// 无写路径；依赖面只保留 outbound（出站可信档守卫），不反向依赖 service。
// 消费形态：
//   - argus qconsole：admin 档 token 拉 API → 落静态页/CLI 报告（离线查看）；
//   - service /console（#27 趋势面）：LoadEvalTrend 只读投影直出（数据源同一
//     聚合面；service→qconsole 单向）。
package qconsole

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/oekit/pkg/httpjson"

	"github.com/yi-nology/argus/internal/outbound"
)

// RepoStatsRow /stats/overview 行（服务端 storage.RepoStats 的 JSON 面）。
// json tag 必须与 storage.RepoStats 逐字对齐（verdict_approve/verdict_comment/
// verdict_request_changes/tokens_used/findings_suppressed）——否则 Snapshot
// 直接 Unmarshal 服务端响应时这五个字段全部落零（#329）。
type RepoStatsRow struct {
	Platform   string `json:"platform"`
	Owner      string `json:"owner"`
	Repo       string `json:"repo"`
	TasksDone  int64  `json:"tasks_done"`
	Approved   int64  `json:"verdict_approve"`
	Commented  int64  `json:"verdict_comment"`
	Rejected   int64  `json:"verdict_request_changes"`
	Tokens     int64  `json:"tokens_used"`
	Suppressed int64  `json:"findings_suppressed"`
}

// UsageRow /usage/monthly 行（quota 与 real 双账本同构）。
type UsageRow struct {
	Platform string `json:"platform"`
	Owner    string `json:"owner"`
	Repo     string `json:"repo"`
	Tokens   int64  `json:"tokens"`
}

// ReasonCount 失败原因/插件表现计数（/metrics 计数器提取）。
type ReasonCount struct {
	Name  string `json:"name"`
	Count uint64 `json:"count"`
}

// EvalTrend 质量趋势点（P2-02 评测基线报告 eval/results/baseline-latest.json
// 的只读投影——字段与 internal/evalq.Report 的 JSON 形态对齐，独立建模避免
// 包耦合；解析容错：缺字段零值安全）。
type EvalTrend struct {
	GeneratedAt time.Time      `json:"generated_at"`
	Model       string         `json:"model"`
	Stability   float64        `json:"stability"`
	Overall     EvalTrendMets  `json:"overall"`
	ByLanguage  []EvalLangMets `json:"by_language"`
}

// EvalTrendMets 评测指标投影。
type EvalTrendMets struct {
	FP   float64 `json:"fp_rate"`
	Miss float64 `json:"miss_rate"`
	P    float64 `json:"precision"`
	R    float64 `json:"recall"`
	// Phase1②：新口径投影（json tag 对齐 evalq.Metrics）。
	CFP       float64 `json:"clean_case_fp_rate"`
	Unlabeled int     `json:"unlabeled_count"`
}

// EvalLangMets 分语言指标投影。
type EvalLangMets struct {
	Language string  `json:"language"`
	FP       float64 `json:"fp_rate"`
	Miss     float64 `json:"miss_rate"`
	// CFP 分语言干净样例误报率（字段对齐分语言 Metrics，json tag 对齐 evalq.Metrics）。
	CFP float64 `json:"clean_case_fp_rate"`
}

// Snapshot 控制台一次聚合的只读快照。
type Snapshot struct {
	GeneratedAt time.Time `json:"generated_at"`
	// Stats 面（/stats/overview）
	WindowDays int            `json:"window_days"`
	RepoRows   []RepoStatsRow `json:"repo_rows"`
	Tasks      int64          `json:"tasks_done"`
	Tokens     int64          `json:"tokens_used"`
	Suppressed int64          `json:"findings_suppressed"`
	Verdicts   struct {
		Approve, Comment, RequestChanges int64
	} `json:"verdicts"`
	// Usage 面（/usage/monthly 双账本）
	Month       string     `json:"month"`
	QuotaTotal  int64      `json:"quota_total"`
	QuotaBudget int64      `json:"quota_budget"`
	RealTotal   int64      `json:"real_total"`
	RealBudget  int64      `json:"real_budget"`
	UsageRows   []UsageRow `json:"usage_rows"`
	// 失败原因归类（/metrics：llmFailovers/pluginFailures/budgetExceeded/qaFailures 等）
	FailReasons []ReasonCount `json:"fail_reasons"`
	// 插件表现（/metrics：pluginFailures 按插件名聚合）
	PluginRows []ReasonCount `json:"plugin_rows"`
	// 插件跳过原因（/metrics：argus_plugin_skipped_total 标签 {reason,tenant}，
	// 无 plugin 标签——按 reason 单列，不混入插件名行，#332）
	PluginSkips []ReasonCount `json:"plugin_skips"`
	// 租户维度（#110：/metrics 的 tenant label 展开成 per-tenant 运营行——
	// SLO/告警按租户钉，混排视图的第一刀）。/metrics 缺位时为空。
	TenantRows []TenantRow `json:"tenant_rows"`
	// 质量趋势（评测基线报告文件，可选——缺文件为 nil）
	EvalTrend *EvalTrend `json:"eval_trend,omitempty"`
}

// metrics 计数器名 → 展示名（失败原因归类词表；argus_* 是 obs 单源命名）。
var failReasonMetrics = []struct {
	metric string
	label  string
}{
	{"argus_llm_failovers_total", "LLM 降级切换"},
	{"argus_plugin_failures_total", "插件失败"},
	{"argus_qa_failures_total", "QA 校验失败"},
	{"argus_budget_exceeded_total", "预算超限"},
	{"argus_events_dropped_total", "事件丢弃"},
	{"argus_notify_failures_total", "通知失败"},
	{"argus_poller_failures_total", "轮询失败"},
	{"argus_migration_lease_lost_total", "迁移租约失守"},
}

// pluginMetrics 插件表现计数器（按 plugin 标签展开）。argus_plugin_skipped_total
// 的标签集是 {reason,tenant}（无 plugin 标签），单列在 pluginSkipsMetric——按
// plugin 展开会产生空名插件行（#332）。
var pluginMetrics = []struct {
	metric string
	label  string
}{
	{"argus_plugin_failures_total", "失败"},
}

// pluginSkipsMetric 插件跳过原因计数器（标签 {reason,tenant}，按 reason 维度展示）。
const pluginSkipsMetric = "argus_plugin_skipped_total"

// TenantRow 单租户运营行（计数器跨其余 label 组合求和；queue 深度取当前值）。
type TenantRow struct {
	Tenant         string `json:"tenant"`
	TasksDone      uint64 `json:"tasks_done"`
	TasksFailed    uint64 `json:"tasks_failed"`
	Tokens         uint64 `json:"tokens"`
	Pending        uint64 `json:"pending"`
	Running        uint64 `json:"running"`
	BudgetExceeded uint64 `json:"budget_exceeded"`
}

// Aggregator 聚合接口（argus qconsole 用 HTTPSource 装配；测试用桩）。
type Aggregator interface {
	Snapshot(ctx context.Context, days int) (*Snapshot, error)
}

// HTTPSource 既有 API 聚合源（Bearer admin 档 token；/metrics 403/404 容忍
// ——只读控制台不因观测面缺位而不可用）。
type HTTPSource struct {
	BaseURL string       // 如 http://argus.internal:8899
	Token   string       // admin 档（/metrics 需要；stats/usage 需 read+行约束）
	Client  *http.Client // nil = 缺省 30s
	// MetricsOverride 直取函数（测试注入桩用；nil = GET {BaseURL}/metrics）
	MetricsOverride func(ctx context.Context) (string, error)
}

// Snapshot 实现 Aggregator：拉 stats/usage/metrics 聚合成快照。
func (h *HTTPSource) Snapshot(ctx context.Context, days int) (*Snapshot, error) {
	if h.Client == nil {
		// 可信档出站守卫：控制台地址来自运维配置（可内网），元数据/链路本地拒绝。
		h.Client = outbound.TrustedClient(&http.Client{Timeout: 30 * time.Second})
	}
	snap := &Snapshot{GeneratedAt: time.Now(), WindowDays: days}

	// /stats/overview
	var stats struct {
		WindowDays int              `json:"window_days"`
		Repos      []RepoStatsRow   `json:"repos"`
		TasksDone  int64            `json:"tasks_done"`
		TokensUsed int64            `json:"tokens_used"`
		Suppressed int64            `json:"findings_suppressed"`
		Verdicts   map[string]int64 `json:"verdicts"`
	}
	if err := h.getJSON(ctx, fmt.Sprintf("/stats/overview?days=%d", days), &stats); err != nil {
		return nil, fmt.Errorf("qconsole: stats/overview: %w", err)
	}
	snap.RepoRows = stats.Repos
	snap.Tasks = stats.TasksDone
	snap.Tokens = stats.TokensUsed
	snap.Suppressed = stats.Suppressed
	snap.Verdicts.Approve = stats.Verdicts["approve"]
	snap.Verdicts.Comment = stats.Verdicts["comment"]
	snap.Verdicts.RequestChanges = stats.Verdicts["request_changes"]

	// /usage/monthly（双账本）
	var usage struct {
		Month      string     `json:"month"`
		Total      int64      `json:"total"`
		Budget     int64      `json:"budget"`
		RealTotal  int64      `json:"real_total"`
		RealBudget int64      `json:"real_budget"`
		Repos      []UsageRow `json:"repos"`
	}
	if err := h.getJSON(ctx, "/usage/monthly", &usage); err != nil {
		return nil, fmt.Errorf("qconsole: usage/monthly: %w", err)
	}
	snap.Month = usage.Month
	snap.QuotaTotal, snap.QuotaBudget = usage.Total, usage.Budget
	snap.RealTotal, snap.RealBudget = usage.RealTotal, usage.RealBudget
	snap.UsageRows = usage.Repos

	// /metrics（失败原因 + 插件表现；缺位容忍）
	if text, err := h.metricsText(ctx); err == nil {
		snap.FailReasons = extractCounters(text, failReasonMetrics)
		snap.PluginRows = pluginRows(text, pluginMetrics)
		snap.PluginSkips = labeledRows(text, pluginSkipsMetric, "reason")
		snap.TenantRows = tenantRows(text)
	}
	return snap, nil
}

// metricsMaxBytes /metrics 文本面单次抓取上限（超限报错而非静默截断
// 半截 prom 文本——半截文本会被解析成「指标缺位」而误报）。
const metricsMaxBytes = 16 << 20

func (h *HTTPSource) metricsText(ctx context.Context) (string, error) {
	if h.MetricsOverride != nil {
		return h.MetricsOverride(ctx)
	}
	raw, err := httpjson.DoRaw(ctx, h.Client, httpjson.Request{
		Method: http.MethodGet,
		URL:    strings.TrimRight(h.BaseURL, "/") + "/metrics",
		Header: func(hd http.Header) {
			if h.Token != "" {
				hd.Set("Authorization", "Bearer "+h.Token)
			}
		},
	}, metricsMaxBytes)
	if err != nil {
		return "", err
	}
	if raw.StatusCode != http.StatusOK {
		return "", fmt.Errorf("metrics: HTTP %d", raw.StatusCode)
	}
	if raw.Truncated {
		return "", fmt.Errorf("metrics: 响应超过 %d 字节上限", metricsMaxBytes)
	}
	return string(raw.Body), nil
}
