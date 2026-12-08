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
}

// When 确定性条件（类型间 AND、同类型值 OR；全空 = 总是参与）。
type When struct {
	Paths         []string `json:"paths,omitempty"`
	Labels        []string `json:"labels,omitempty"`
	Events        []string `json:"events,omitempty"`
	MinImpactRisk string   `json:"min_impact_risk,omitempty"` // V13-c：low|medium|high
}

// Limits 执行限制（V13 只暴露并行度；步数上限为常量）。
type Limits struct {
	MaxParallel int `json:"max_parallel,omitempty"`
}

// Template 内置模板（静态示例，不含部署相关字段）。
type Template struct {
	Slug        string `json:"slug"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Config      Config `json:"config"`
}
