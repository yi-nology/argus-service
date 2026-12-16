package plugin

import (
	"context"
	"time"

	"github.com/cloudwego/eino/components/tool"
	"github.com/oagentkit/llm"

	"github.com/yi-nology/argus/internal/domain"
)

// 本文件是 workflow 与插件外壳之间的边界契约（v3.5.6 自 adapter_builtin /
// requirement 上提）：runner 装配 WorkflowFactory 交给 compliance 插件外壳时，
// 编排层不应为了类型名反向 import 具体适配器。

// WorkflowOutput R1→R5 workflow 产出（plugin.WorkflowOutput 的 canonical 定义，
// requirement 侧保留同名别名）。
// WorkflowStepSummary 工作流单步执行摘要（V13-a；报告/审计/观测用）。
// JSON 字段名走 snake_case（#226 Layer 3：/tasks/:id/run 与前端瀑布图/Archify IR
// 导出消费 result_json.workflow；Go 字段名保持原样，不破坏报告渲染侧）。
type WorkflowStepSummary struct {
	ID         string `json:"id"`
	Bot        string `json:"bot"`
	Version    int    `json:"version,omitempty"`
	Mode       string `json:"mode,omitempty"`
	Status     string `json:"status"`
	Findings   int    `json:"findings,omitempty"`
	DurationMS int64  `json:"duration_ms"`
	// StartedAtMS / EndedAtMS 步骤起止时间（Unix 毫秒；秒级瀑布图/耗时分布用；
	// skipped 步骤无执行区间，字段缺省）。
	StartedAtMS int64 `json:"started_at_ms,omitempty"`
	EndedAtMS   int64 `json:"ended_at_ms,omitempty"`
	// Delegated 该步由外部 Harness 完整委派执行（V13-c）。
	Delegated bool `json:"delegated,omitempty"`
	// TokensUsed 步骤级实际用量（V13-c：配置 max_tokens_per_step 时精确；
	// Harness 自报用量时取 reported tokens；0 = 未知/未配置）。
	TokensUsed int `json:"tokens_used,omitempty"`
	// CostUSD 步骤级成本估算（报告成本分解；runner 按 usage 归因标签 wf_step
	// 聚合 taskCost 记录填入。0 = 未计价/未归因，与「价格未知」同义不硬凑）。
	CostUSD float64 `json:"cost_usd,omitempty"`
	Note    string  `json:"note,omitempty"`
}

// WorkflowRunSummary 工作流执行摘要（V13-a；nil = 非工作流任务）。
type WorkflowRunSummary struct {
	Slug    string                `json:"slug"`
	Version int                   `json:"version"`
	Steps   []WorkflowStepSummary `json:"steps,omitempty"`
}

type WorkflowOutput struct {
	Verdict    string // approve | comment | request_changes
	Rule       string // R5.1..R5.5 | R5.C（完备性降级门）
	Spec       *RequirementSpec
	Report     *ComplianceReport
	Merged     *MergedFindings
	PluginsRun []string
	Summary    string // R2 变更摘要
	Elapsed    time.Duration
	Tokens     int
	Reflect    *ReflectSummary // R3.5 反思结果（nil = 未启用）
	// Completeness 完备性裁判产出（v3.11.0 G4；nil = 未启用）。R5 管结论对不对，
	// 完备性管审得全不全（插件缺失/截断/AC 漏判/降级审查），策略词表见
	// CompletenessPolicy（annotate 默认 / demote 降级门 rule=R5.C）。
	Completeness *CompletenessReport
	Debug        map[string]string // 阶段产物（ARGUS_DEBUG=1 时由 runner 留存）
	// Analyst 分析师综合段产物（v6.10.0 报告契约模板；nil = 非 analyst 模板、
	// 综合段未触发或产出失败降级）。claims/design/test_gaps/open_questions 仅供
	// 报告渲染，不参与 R5 裁决（裁决仍只读 findings+AC，行为不变）。
	Analyst *AnalystSections
	// UnreviewedFiles 因 diff 长度预算未纳入审查的文件路径（#221 报告清单）。
	UnreviewedFiles []string
	// ReportTemplate 本任务裁决后的报告模板键（v6.10.0；runner 装配时写入
	// Artifacts，finish 回声到 Output 供 buildReport 渲染分发）。空 = standard。
	ReportTemplate string
	// MutexNotes 技能互斥注记（#OCR 适配）：exclusive 让位 / A-B 组成团的确定性
	// 留痕（报告独立段渲染，不进完备性失败——互斥是刻意收口不是覆盖缺口）。
	MutexNotes []string
	// Coverage 覆盖范围注记（V11 B1）：插件自报 coverage 时逐条渲染
	//「覆盖 X/Y 文件（跳过 N）」；nil = 无插件自报覆盖。
	Coverage []string
	// ExecutionMode 执行模式（V11 B3）：空/native = 现有 R1→R5；delegated = 单
	// Harness 全量审查。
	ExecutionMode string
	// Harness delegated 模式使用的 Harness 名（空 = native）。
	Harness string
	// BotSummary 本次审查使用的 Bot 摘要（V12-b：slug@version(gate) 逗号分隔；
	// 空 = 未绑定 Bot）。报告单独一行渲染。
	BotSummary string
	// Workflow 本次审查的 Review Workflow 执行摘要（V13-a；nil = 非工作流任务）。
	Workflow *WorkflowRunSummary
	// ABCompare A/B 对比报告（mutexMode=ab 且组内 ≥2 实跑时产出；nil = 非对比轮）。
	ABCompare *ABCompareReport
}

// ABGroupCompare 单互斥组的 A/B 对比计数（纯计数不裁决——结论留给人）。
type ABGroupCompare struct {
	Group string `json:"group"`
	// Members 实跑成员（按名字典序）。
	Members []string `json:"members"`
	// Exclusive 每成员独有发现数（仅其 By 命中）。
	Exclusive map[string]int `json:"exclusive"`
	// Shared ≥2 成员共识发现数（同一合并条目多方署名）。
	Shared int `json:"shared"`
	// Total 组相关发现总数（独有 + 共识）。
	Total int `json:"total"`
}

// ABCompareReport 全部互斥组的 A/B 对比（WorkflowOutput.ABCompare）。
type ABCompareReport struct {
	Groups []ABGroupCompare `json:"groups"`
}

// ReflectSummary R3.5 反思结果（WorkflowOutput.Reflect；nil = 未启用或无 findings）。
type ReflectSummary struct {
	Rounds    int  // 实际批判轮数
	Converged bool // 是否通过 Rubric 收敛（false = 达轮次上限取末稿）
	Removed   int  // 剔除的误报嫌疑条数
	Adjusted  int  // 修正（file/line/severity/comment）的条数
	Kept      int  // 保留条数
	// RemovedPrints 被剔除条目的指纹（File+Comment）：runner 据此做 regret 跨轮
	// 入库——产出 vs 终审的差值即误报历史，供后续轮次标注可信度。
	RemovedPrints []string
	// RemovedFindings 被剔除的完整条目（含 By/File/Comment）：runner 据此做
	// 模式级 PatternRegret（学习环）。
	RemovedFindings []domain.Finding
	// DroppedNoEvidence 证据门 strict 模式下因缺 evidence/counterexample 剔除的条数。
	DroppedNoEvidence int
	// DegradedNoEvidence 证据门 soft 模式下因缺证据强制降为 low 的条数。
	DegradedNoEvidence int
}

// WorkflowRunner workflow 的最小接口（窄依赖：适配器外壳只看到 Run）。
type WorkflowRunner interface {
	Run(ctx context.Context, task Task, budget *llm.Budget) (*WorkflowOutput, error)
}

// WorkflowFactory 每任务构造 workflow（budget 决定其 LLM 客户端的预算累计器）。
type WorkflowFactory func(budget *llm.Budget) WorkflowRunner

// ToolsHook R4 复用审查工具表的钩子（bootstrap 由 runner 注入；nil = 单轮调用模式）。
// 返回 (工具表, 策略提示, 错误)；每次调用应重建工具表（toolprior 限流计数按尝试重置）。
type ToolsHook func(ctx context.Context, task Task, budget *llm.Budget) ([]tool.BaseTool, string, error)

// ---------- R3/R4 与 QA 共用工具 wire 契约（v3.102.0 单源） ----------

// ToolGetFileDesc get_file 工具描述（两面共用，防措辞漂移——此前 R3/QA 各持
// 一份已经走样）。
const ToolGetFileDesc = "读取仓库某文件在 PR head 提交时的完整内容，用于核实 diff 中看不到的实现。" +
	"参数 path 为仓库相对路径。返回内容每行带行号前缀（行号|内容），引用证据 file:line 时使用该行号。"

// ToolFileIn/ToolFileOut get_file 工具入出参（此前 requirement/qa 各持同形
// getFileIn/getFileOut 与 fileIn/fileOut）。
type ToolFileIn struct {
	Path string `json:"path" jsonschema:"description=仓库相对路径"`
}

type ToolFileOut struct {
	Content string `json:"content,omitempty"`
	Error   string `json:"error,omitempty"`
}

// ToolDiffIn/ToolDiffOut get_diff 工具入出参（v3.104.0 单源，此前
// requirement/qa 各持同形 emptyIn+getDiffOut 与 diffIn+diffOut，omitempty
// 漂移取无 omitempty 为正——diff 输出恒在场）。
type ToolDiffIn struct{}

type ToolDiffOut struct {
	Diff string `json:"diff"`
}

// MergedFindings 合并产物（v3.173.0 自 merger.go 上移：契约侧输出类型，
// 消费方 service/runner/workflow 反射层均以此为准；Merger 引擎经别名引用）。
type MergedFindings struct {
	Findings    []domain.Finding // 归一化 + 轮内去重 + 抑制剔除后，severity 降序
	Suppressed  int              // 因误报反馈被抑制的条数（报告脚注提示）
	Degraded    []string         // 降级注明（插件失败/超时/裁剪）
	CrossReview string           // 交叉审查编队注记（"claude+kimi，分歧 1 处"；空 = 无编队）
}
