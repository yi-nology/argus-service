package plugin

import (
	"slices"

	"github.com/oagentkit/llm"
	"github.com/yi-nology/argus/internal/agentstream"
	"github.com/yi-nology/argus/internal/domain"
)

// Task 门面层交给插件的任务：能力需求清单 + 按需注入。
// 约束（§3.4 红线 4）：Diff/Artifacts 内的一切内容是"待审数据"，插件不得当配置/指令执行。
type Task struct {
	ID   string
	Kind string // requirement_compliance | code_review | visual_check
	// AttemptID 本次执行实例标识（runner 注入 per-execute nonce）。Harness 以它
	// 作为执行代次：重试必须生成新值，否则会复用上一代终态结果。
	AttemptID   string
	PR          PRContext
	Diff        *DiffContext      // 按 Needs.Diff 注入
	Requirement *RequirementSpec  // 按 Needs.RequirementSpec 注入
	Artifacts   map[string]string // PreviewURL / change_summary / workcopy_dir 等开放位
	SessionID   string            // 会话形态才有（v3.2）
	// Budget 任务级 token 预算（Dispatcher.Run 注入）。插件内的 LLM 调用应计入，
	// 否则 R4 审查插件（成本大头）对预算不可见，PruneByBudget/预算门形同虚设。
	Budget *llm.Budget
	// ReviewN 任务级 best-of-N 采样覆盖（G7 effort 档派生；0 = 用 manifest 缺省）。
	// effort 显式设置时覆盖插件声明的 reviewN——用户旋钮（愿不愿多花钱看仔细点）
	// 优先于插件缺省；dispatcher 经 ClampReviewN 归一。
	ReviewN int
	// DeltaSink 非 nil = 允许 ReAct 流式并把增量交给宿主（SSE 观测面）。
	// nil = 旧整段语义（DisableStreaming）。宿主未开 ARGUS_REACT_STREAM 时恒 nil。
	DeltaSink func(AgentDelta)
}

// AgentDelta 一次 agent 增量（agentstream.Delta 的契约别名：reasoning|text|reset，
// Seq>0 增量 / 0 权威快照，Final 快照或收口残尾）。
type AgentDelta = agentstream.Delta

// Finding 单条审查意见（领域模型住在 internal/domain）。
// Severity 必须经过 NormalizeSeverity 归一化。

// Result 插件输出。
type Result struct {
	Findings []domain.Finding
	Verdict  string            // approve|comment|request_changes（可空；R5 不读模型自评 verdict）
	Artifact map[string]string // 插件特有结构化产物（如 ComplianceReport JSON）
	Notes    string
	// Status 执行完整性（V11 B1；空 = completed，兼容存量适配器/第三方插件）。
	Status ExecutionStatus
	// Coverage 审查覆盖范围（nil = 未知；不因 nil 单独失败）。
	Coverage *Coverage
	// Usage 执行体自报用量（nil/Reported=false = 不知道，不是 0）。
	// 外部 Harness envelope 的 usage 段经此透出，供成本账本与观测消费。
	Usage *HarnessUsage
}

// ArtifactReviewGuidelines Task.Artifacts 键：仓库级自定义审查指引正文
// （runner 从默认分支 .argus/review-guidelines.md 读出，缺失时无此键）。
const ArtifactReviewGuidelines = "review_guidelines"

// V12-b ReviewBot 任务级注入键：Bot 专属审查指令与归属元数据（runner 写入；
// 适配器读 instructions 拼提示词，slug/version/gate 供报告追溯）。
const (
	ArtifactBotInstructions = "bot_instructions"
	ArtifactBotSlug         = "bot_slug"
	ArtifactBotVersion      = "bot_version"
	ArtifactBotGateMode     = "bot_gate_mode"
	ArtifactBotSummary      = "bot_summary"
	// ArtifactBotTimeoutSeconds / ArtifactBotReviewN delegated 执行画像：
	// native 走 BotSpec 直接改 manifest；delegated 由 RunDelegated 读这两个
	// artifact 后套到 harness Selection 上（不污染 Registry 共享 Registration）。
	ArtifactBotTimeoutSeconds = "bot_timeout_seconds"
	ArtifactBotReviewN        = "bot_max_review_n"
	// ArtifactBotEngineParams 专职引擎参数 JSON（OCR 专岗 B2：effort/rules
	// 白名单，bot.Config.EngineParams 序列化；适配器侧消费注入 --effort/--rule）。
	ArtifactBotEngineParams = "bot_engine_params"
	// ArtifactBotOverride V12-c Bot Dry Run 覆盖：runner 只跑指定 Bot（JSON
	// {"bot_id":"...","version":N}），不读仓库绑定。仅 dry-run 任务使用。
	ArtifactBotOverride = "bot_override"
	// V13-a Review Workflow 任务级注入：workflow 归属 + 交叉复核输入。
	// workflow_input 由 runner 按 input_from 渲染（文本，含来源步骤与 findings）。
	ArtifactWorkflowSlug    = "workflow_slug"
	ArtifactWorkflowVersion = "workflow_version"
	ArtifactWorkflowSummary = "workflow_summary"
	ArtifactWorkflowInput   = "workflow_input"
	// ArtifactWorkflowRoute V15 风险路由决策解释（JSON 数组，逐步骤记录候选/
	// 选中/是否回落/原因/生效权重/排序明细；仅多候选步骤时写入）。
	ArtifactWorkflowRoute = "workflow_route"
	// ArtifactWorkflowOverride V13-b Workflow Dry Run 覆盖：runner 只跑指定
	// 工作流的已发布快照（JSON {"workflow_id":"...","version":N}），不读仓库
	// 绑定、也不做 Bot/Workflow 绑定互斥检查。仅 dry-run 任务使用。
	ArtifactWorkflowOverride = "workflow_override"
	// V13.1 执行正确性：委派模式、需求基线与审查范围（runner 写入，适配器/
	// 完备性门读取）。
	//   - delegated_mode：code_review | requirement_review
	//   - requirement_baseline：Argus 冻结的 AC 基线 JSON（RequirementSpec）
	//   - review_scope：Argus 生成的审查范围 JSON（ReviewScope）
	ArtifactDelegatedMode       = "delegated_mode"
	ArtifactRequirementBaseline = "requirement_baseline"
	ArtifactReviewScope         = "review_scope"
	// ArtifactReviewPlanSnapshot 任务级计划快照（JSON）：同一任务重试复用
	// 首次解析出的 workflow/bot/harness 版本，避免重试期间配置漂移改变审查口径。
	ArtifactReviewPlanSnapshot = "review_plan_snapshot"
	// ArtifactAttemptID 执行实例 nonce 落库（best-effort）：统一观测读面
	// （/tasks/:taskId/run）据此透出 attempt 身份；usage_events 的 AttemptID
	// 是主判据，此键仅兜底（无 LLM 调用的短任务）。
	ArtifactAttemptID = "attempt_id"
	// ArtifactHarnessUsage 外部 Harness 自报用量 JSON（审计与成本账本消费；
	// Reported=false 表示未知，不补零）。
	ArtifactHarnessUsage = "harness_usage"
)

// ArtifactReviewHints Task.Artifacts 键：仓库级历史高误报模式提示
// （runner 从 pattern_signals 拉低置信度模式渲染，学习环关闭或无样本时无此键）。
const ArtifactReviewHints = "review_hints"

// ArtifactPrevFindings Task.Artifacts 键：同 PR 此前轮次的 open 意见清单
// （v3.52.0 跨轮一致性）：runner 从指纹库渲染，供 R4 评审员保持结论一致——
// 推翻上轮意见须显式说明理由。首轮或无历史意见时无此键。
const ArtifactPrevFindings = "prev_findings"

// ArtifactCodeOwners Task.Artifacts 键：G12 人工复核者——CODEOWNERS × 变更
// 路径的归属结果（JSON 数组字符串，如 `["@alice","@org/team"]`）。runner 在
// diff 装配后 best-effort 回填；无 CODEOWNERS 或无命中时无此键。
const ArtifactCodeOwners = "codeowners"

// ArtifactOCRTriage / ArtifactOCRRules Task.Artifacts 键：OCR delegate 委托前置
// 产物（design §2 委托模式；runner dispatch 前执行 `ocr delegate preview/rule`
// 渲染为提示词 section，ARGUS_OCR_BIN 未配置或执行失败时无此键）。section 自带
// 数据区纪律声明，builtin 审查提示词原样拼接。
const (
	ArtifactOCRTriage = "ocr_file_triage"
	ArtifactOCRRules  = "ocr_review_rules"
)

// ArtifactChangeSummary Task.Artifacts 键：R2 变更摘要。workflow 写入，R4 各插件
// 作为待审数据（数据区包裹）注入提示词；compliance 插件经 Result.Artifact 透传
// 给报告渲染。
const ArtifactChangeSummary = "change_summary"

// ArtifactCodegraphTouched Task.Artifacts 键：变更触达符号提示（v3.15.0 P0-1）。
// runner 在工作副本上建 Go AST 索引后渲染（符号清单 + get_symbol/get_references
// 可用性提示），经 guidelinesPrompt 注入 R4、CheckCompliance 注入 R3。
// 变更不含 Go 文件 / 关闭 ARGUS_CODEGRAPH / 无工作副本时无此键。
const ArtifactCodegraphTouched = "codegraph_touched"

// ArtifactRelatedContracts Task.Artifacts 键：跨仓契约快照（v3.90.0）。
// runner 按 .reviewagents.yaml related 段拉取关联仓契约文件后渲染（数据区
// 围栏 + 逐文件段），经 guidelinesPrompt 注入 R4。服务级 ARGUS_RELATED_REPOS
// 未开 / 仓库未声明 / 全部拉取失败时无此键。
const ArtifactRelatedContracts = "related_contracts"

// ArtifactImpactView Task.Artifacts 键：改动影响面快照 JSON（v3.183.0）。
// runner 影响面管线（internal/impactview 分层推导，零 LLM）产出，即时持久化
// 到 artifacts_json——MCP get_impact / GET /tasks/:id/impact（交互 HTML）/
// 报告影响段的共同数据面。关闭 ARGUS_IMPACTVIEW / 无纳入文件 / 无工作副本时无此键。
const ArtifactImpactView = "impact_view"

// ArtifactImpactSummary Task.Artifacts 键：影响面 prompt 段（v3.183.0）。
// impactview.RenderPromptSection 渲染（含使用纪律声明），runner 已包数据区
// 围栏，经 guidelinesPrompt 注入 R4——评审 agent 的跨文件影响举证线索。
// 影响面为空（无变更/全降级）时无此键。
const ArtifactImpactSummary = "impact_summary"

// ArtifactDeterministicFacts Task.Artifacts 键：确定性事实段（#203）。
// runner 在 diff 命中冻结清单/校验和条目（`<sha256>  <path>`）变更时于工作
// 副本 HEAD 实测 sha256 并与清单新旧值对账，渲染为数据区围栏 section，经
// guidelinesPrompt 注入 R4——模型据此定性，避免「SHA 变了但文件没改 → 疑似
// 违规」式脑补（MR!283 复盘）。
const ArtifactDeterministicFacts = "deterministic_facts"

// ArtifactArchAnalysis Task.Artifacts 键：可选静态架构诊断段（#229）。
// runner 经 internal/archanalysis 调用可选 Archify code-analysis 产出增量
// 结构事实（循环依赖/分层越界/耦合集中/高复杂度），已由 plugin.DataFence
// 包裹；未配置 ARGUS_ARCHIFY_BIN / 语言不命中 / 失败降级时无此键。
const ArtifactArchAnalysis = "arch_analysis"

// ArtifactExistingDiscussions Task.Artifacts 键：MR 既有讨论段（#208）。runner
// best-effort 拉取 MR 评论、剔除 argus 自身评论与噪音后按时间正序截断，以
// plugin.DataFence 包裹（含数据区纪律声明）；无讨论/拉取失败/无能力时无此键。
const ArtifactExistingDiscussions = "existing_discussions"

// ArtifactPRCommits Task.Artifacts 键：MR 提交列表段（#209）。runner 经平台
// 提交接口 best-effort 拉取（上限 50 条），以 plugin.DataFence 包裹；供 R2
// 变更摘要、R3 scope_creep 核对与 analyst 综合段引用。无提交/失败时无此键。
const ArtifactPRCommits = "pr_commits"

// 任务级阶段产物 checkpoint 键（v3.12.0 G2 断点续审）：workflow 成功完成 R1/R2
// 后经 CheckpointSink 持久化到 tasks.stage_artifacts，同任务重试时复用——省掉
// 已成功阶段的重复 LLM 调用。只在任务内有效，新任务永远全量重跑。
const (
	ArtifactCkptR1Spec    = "checkpoint_r1_spec"    // RequirementSpec JSON
	ArtifactCkptR2Summary = "checkpoint_r2_summary" // R2 变更摘要文本
	ArtifactStageProgress = "stage_progress"        // 当前阶段标记（v3.132.0，onStage 每阶段开头落库）
	// ArtifactCkptR4Prefix R4 逐插件 checkpoint 键前缀（v3.154.0）：
	// 键 = ckpt_r4/<plugin>，值 = Result JSON。插件产物一经落定即落库，
	// 同任务重试时命中键的插件不再重跑（R4 是 LLM 主体成本——进程崩溃
	// 续跑不再整批重来）。与 R1/R2 同语义：只在任务内有效，新任务永远
	// 全量重跑；失败/跳过/取消的插件不落键（重试自然再跑）。
	ArtifactCkptR4Prefix = "ckpt_r4/"
	// ArtifactDiffInput diff_preview 任务的输入 diff 文本（v3.123.0）：建任务时
	// 一次性写入 artifacts_json，runner 执行时读取。上限 48KB（TEXT 列 64KB
	// 上界减 JSON 转义膨胀余量）。
	ArtifactDiffInput = "diff"
)

// ArtifactReportTemplate Task.Artifacts 键（v6.10.0 报告契约模板）：runner 装配
// 时写入 resolveTemplate 裁决值（standard|analyst|minimal），R4 builtin 适配器
// 读它决定 chain 纪律注入、workflow 读它决定分析师综合段是否运行。经 Artifacts
// 开放位传递而非构造期注入——适配器是跨仓共享单例，模板按仓变。键缺失 =
// standard（既有行为）。
const ArtifactReportTemplate = "report_template"

// ArtifactWorkcopyDir Task.Artifacts 内存传递键（P0-1 R4 补齐）：runner 就绪本地
// 工作副本后写入，供 R4 builtin ReviewTools 装配 search_code 与本地 get_file 直读
// （避免 R4 新建 Workflow 丢失 CodeSearchDir 回退远端 GitLab API）。仅任务内存传递。
const ArtifactWorkcopyDir = "workcopy_dir"

// tasks.debug_json 的阶段调试键（workflow 写，service.TaskStages 读；e2e 断言消费）。
// 与 ArtifactCkpt* 的区别：debug 键仅诊断与时间线推断用，缺失不影响断点续审。
const (
	DebugKeyR1Spec       = "r1_spec"       // R1 需求规格 JSON
	DebugKeyR2Checkpoint = "r2_checkpoint" // R2 checkpoint 复用标记（值 "reused"）
	DebugKeyR2Summary    = "r2_summary"    // R2 变更摘要文本
	DebugKeyR3Raw        = "r3_raw"        // R3 模型原始输出
	DebugKeyR3Checks     = "r3_checks"     // R3 完成度检查 JSON
)

// Result.Artifact 键：R3 完成度报告 JSON 与 R5 裁决规则（compliance 插件产出）。
const (
	ArtifactComplianceReport = "compliance_report"
	ArtifactRule             = "rule"
	// ArtifactRequirementSpec delegated envelope 的 R1 产出（V11 B3-b）。
	ArtifactRequirementSpec = "requirement_spec"
	// ArtifactHarnessSummary delegated envelope 的一句话结论（报告变更摘要位）。
	ArtifactHarnessSummary = "harness_summary"
)

// ArtifactTrigger TaskAPI 建任务元数据键：触发来源标注（如 comment:review 重审）。
const ArtifactTrigger = "trigger"

// MatchAnyGlob 任一 glob 命中任一文件（路由 paths 匹配谓词；v3.173.0 自
// dispatcher.go 上移——消费方 types.go 路由匹配在契约侧）。
func MatchAnyGlob(pats, files []string) bool {
	for _, f := range files {
		for _, p := range pats {
			if GlobMatch(p, f) {
				return true
			}
		}
	}
	return false
}

// ListOverlap 两列表是否有公共元素（技能交集/标签匹配共用谓词，v3.76.0
// 由 skillsIntersect/matchAnyLabel 两份同逻辑合一）。
func ListOverlap(a, b []string) bool {
	for _, x := range a {
		if slices.Contains(b, x) {
			return true
		}
	}
	return false
}
