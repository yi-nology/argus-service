// Package reviewflow —— V13 Review Workflow 配置协议（argus.workflow/v1）。
//
// 边界：本包只做纯配置解析/校验（未知字段拒绝、DAG 环检测、步骤上限）；
// Bot 是否存在/已发布、harness 信任锚、仓库绑定等运行期校验在 service/runner。
package reviewflow

// SchemaV1 工作流配置协议版本（导出/导入/版本快照共用）。
const SchemaV1 = "argus.workflow/v1"

const (
	// MaxConfigBytes 配置 JSON 上限。
	MaxConfigBytes = 64 << 10
	// MaxSteps 单工作流步骤硬上限（V13 确定性编排；超出拒绝发布）。
	MaxSteps = 8
	// MaxParallel 单层最大并行度硬上限。
	MaxParallel = 4
	// DefaultMaxParallel 缺省并行度。
	DefaultMaxParallel = 3
	// 单步 token 预算边界（V13-c；0 = 不限制）。
	MinTokensPerStep = 100
	MaxTokensPerStep = 50_000_000
	// MaxNameBytes / MaxDescriptionBytes 展示字段上限。
	MaxNameBytes        = 128
	MaxDescriptionBytes = 512
	// MaxStepIDLen step id 最大长度（含首字符）。
	MaxStepIDLen = 32
	// MaxBotSlugLen Bot slug 最大长度（与 internal/bot 对齐）。
	MaxBotSlugLen = 64
	// MaxPaths / MaxLabels / MaxEvents 条件各维上限（与 Bot triggers 对齐）。
	MaxPaths  = 64
	MaxLabels = 32
	MaxEvents = 16
	// MaxTriggerValueBytes 单个条件值上限。
	MaxTriggerValueBytes = 512
	// MaxCandidates 单步风险路由候选 Bot 上限（V15）。
	MaxCandidates = 8
)

// Config 工作流配置（schema v1）。步骤按 needs 组成 DAG。
type Config struct {
	SchemaVersion string `json:"schema_version"`
	Slug          string `json:"slug"`
	Name          string `json:"name"`
	Description   string `json:"description,omitempty"`
	Steps         []Step `json:"steps"`
	Limits        Limits `json:"limits,omitempty"`
}

// Step 单步：引用一个已发布 Bot（单 Harness），可声明依赖与条件。
type Step struct {
	ID         string   `json:"id"`
	Bot        string   `json:"bot"`
	BotVersion int      `json:"bot_version,omitempty"` // 0 = 跟随运行时 current_version
	Mode       string   `json:"mode,omitempty"`        // review（缺省）| cross_review
	Needs      []string `json:"needs,omitempty"`
	InputFrom  []string `json:"input_from,omitempty"` // 仅 cross_review：读取哪些步骤的 findings
	When       When     `json:"when,omitempty"`
	// Candidates 风险路由候选 Bot slug 列表（V15；bot 必须在列，且恒为默认回落：
	// 生效顺序以 bot 打头，其余按配置顺序）。为空 = 单 Bot 既有行为（向后兼容）。
	Candidates []string `json:"candidates,omitempty"`
	// RoutePolicy 步骤级风险路由策略覆盖（V15；仅配置 candidates 时允许）。
	RoutePolicy *RoutePolicy `json:"route_policy,omitempty"`
}

// RoutePolicy 步骤级风险路由策略（V15）：基于历史 benchmark 报告 + 线上反馈
// 统计对 candidates 排序选优；未配置字段沿用 reviewintel 缺省策略。
type RoutePolicy struct {
	// RiskLevel 固定风险档（low|medium|high）；空 = 按运行期影响面风险。
	RiskLevel string `json:"risk_level,omitempty"`
	// MaxCostUSD >0 时过滤平均成本高于上限的候选。
	MaxCostUSD float64 `json:"max_cost_usd,omitempty"`
	// MinAccuracy >0 时过滤 verdict 准确率低于下限的候选。
	MinAccuracy float64 `json:"min_accuracy,omitempty"`
	// MinCases 历史样本数下限（0 = 沿用缺省 1）。
	MinCases int `json:"min_cases,omitempty"`
	// FeedbackWeight 线上人工反馈误报率混入权重 [0,1]；nil = 沿用缺省。
	FeedbackWeight *float64 `json:"feedback_weight,omitempty"`
	// Weights 显式评分权重（配置后对所有风险档统一生效）。
	Weights *RouteWeights `json:"weights,omitempty"`
}

// RouteWeights 风险路由评分权重（非负）。
type RouteWeights struct {
	Accuracy      float64 `json:"accuracy"`
	FalsePositive float64 `json:"false_positive"`
	Cost          float64 `json:"cost"`
	Latency       float64 `json:"latency"`
}

func (w RouteWeights) sum() float64 {
	return w.Accuracy + w.FalsePositive + w.Cost + w.Latency
}

// When 确定性条件：同类型值 OR；类型间由 Match 控制——
// match=all（缺省）每个已配置类型都要命中；match=any 任一类型命中即参与。
// 全空 = 总是参与。
type When struct {
	Paths  []string `json:"paths,omitempty"`
	Labels []string `json:"labels,omitempty"`
	Events []string `json:"events,omitempty"`
	Match  string   `json:"match,omitempty"` // all|any；空 = all
	// MinImpactRisk 影响面风险下限（V13-c）：已知风险低于阈值时步骤跳过；
	// 风险未知（影响面关闭/构建失败）按参与处理（fail-open，避免静默漏审）。
	MinImpactRisk string `json:"min_impact_risk,omitempty"`
}

// Limits 执行限制（V13-c 增加单步 token 预算；步数上限为常量）。
type Limits struct {
	MaxParallel int `json:"max_parallel,omitempty"`
	// MaxTokensPerStep 单步 token 预算（0 = 不限制；V13-c 步骤级预算）。
	// 仅对工作流编排生效：每步独立子预算，用尽后该步内后续插件被跳过，
	// 实际用量回灌任务级累计器并记入步骤摘要。
	MaxTokensPerStep int `json:"max_tokens_per_step,omitempty"`
}

// Template 内置模板（静态示例，不含部署相关字段）。
type Template struct {
	Slug        string `json:"slug"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Config      Config `json:"config"`
}
