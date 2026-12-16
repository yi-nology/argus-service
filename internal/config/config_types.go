// config_types.go —— Config 服务全局配置结构（按配置域分组，注释见各字段）。

package config

import "time"

// Config 服务全局配置。
type Config struct {
	Addr               string
	DBDSN              string
	APIToken           string // 空 = 关闭鉴权（仅学习期允许，启动时告警）
	BotUsername        string
	SkipDraft          bool
	MaxConcurrentTasks int
	// PluginMaxConcurrent 单任务内插件 fan-out 的最大并发数（ARGUS_PLUGIN_MAX_CONCURRENT，深挖修复：原硬编码 2 不可调）。防百炼等 API burst 429。
	PluginMaxConcurrent int
	MaxDiffChars        int // <=0 表示按公式动态计算
	// GetFileMaxRunesOverride / GetIssueMaxRunesOverride R3 get_file/get_issue 工具进上下文的截断上限显式覆盖（ARGUS_GET_FILE_MAX_RUNES / ARGUS_GET_ISSUE_MAX_RUNES）。<=0 = 按窗口公式派生（含 min floor）。显式值优先：给「按质量容忍收紧」留的旋钮。
	GetFileMaxRunesOverride  int
	GetIssueMaxRunesOverride int
	TaskTokenBudget          int // <=0 = 按公式动态计算（EffectiveTaskTokenBudget）
	ReportMeta               bool
	// ReportTemplate / ReportMode 报告面服务级默认（ARGUS_REPORT_TEMPLATE v6.10.0 / ARGUS_REPORT_MODE #137）：模板空/非法回退 standard；模式词表 simple|detailed|both 非法回退 detailed（零漂移）；按仓配置优先（reporttmpl / reportmode Resolve）。
	ReportTemplate string
	ReportMode     string
	// PIIMask 出站评论值面 PII 脱敏（ARGUS_PII_MASK；v6.16.0 合规面，缺省开）：手机号/身份证打码+透明脚注（gak pii 四重校验），与 logredact 键名面互补；类证件号串可能误报（评测护栏在案）。
	PIIMask      bool
	PluginsFile  string
	SkillsDir    string
	WorkRoot     string
	KnowledgeDir string // RAG 知识库目录（markdown）；目录不存在时知识检索禁用
	Platforms    map[string]PlatformConfig
	platformEnv  map[string]PlatformConfig // env 装配快照（v9.7.0：覆盖继承 + 删除回退）
	LLM          LLMConfig
	// TenantProfiles 每租户覆盖表（#95/#96/#97/#101/#90，ARGUS_TENANT_PROFILES
	// JSON 文件装载）。resolver ProfileFor 单点消费；空 = 全租户回落全局默认。
	TenantProfiles map[string]TenantProfile
	Version        string
	// 轮询兜底任务源（v3.0.1 改造）：平台入站 webhook 不可达时的替代来源。
	PollInterval time.Duration // 0 = 关闭
	PollRepos    string        // "platform:owner/repo" 逗号分隔

	// webhook 启动期幂等确保（v5.4.1，上游 go-git-platform EnsureWebhook）：PublicURL 非空且 EnsureWebhook=true 时，对 PollRepos 逐仓确保回调 {PublicURL}/webhook/{platform} 存在（不存在建、事件集漂移重建、secret 经 UpdateWebhook 每次启动重断言——平台侧 secret write-only 不可比对，Ensure 对已存在钩子报 unchanged，必须显式补写才能自愈轮换）。失败仅告警不阻塞启动（poller 兜底仍在）。
	PublicURL     string // ARGUS_PUBLIC_URL：平台可达的本服务地址（无端口默认 8899 形态）
	EnsureWebhook bool   // ARGUS_ENSURE_WEBHOOK（默认关）

	// octopus IM 推送（v3.1）：终态经 octopus /api/v2/send/quick 发消息。URL 空 = 禁用。
	OctopusURL       string
	OctopusChannelID int64
	OctopusUser      string // 机器账号（X-User-Id，默认 argus-bot）
	OctopusToken     string // 可选 Bearer

	// 仓库级月度 token 预算（v3.1）：单仓库本月 done 任务累计消耗上限，超限任务直接 failed（不调 LLM）。0 = 关闭（缺省）。
	RepoMonthlyTokenBudget int
	// RealTokenBudget 真实消费账月度上限（v6.9.0 P1-06，#11）：全部终态任务 token 聚合口径的独立上限；超限 → 新任务失败终态 + 告警指标，配额账（done 口径）语义不回退。0 = 关。
	RealTokenBudget int
	// BudgetEnforcement 预算「判定不可得」强制模式（Phase1①，spec §2.1）：soft（缺省）= 存储/租约故障时 fail-open 放行（历史可用性语义）；hard = 同窗口 fail-closed，拒绝启动新计费调用（成本敏感环境）。额度不足两模式均 fail-closed（既有语义，与本开关无关）。词表归一见 budgetEnforcement()。
	BudgetEnforcement string

	// LLMCostPromptPer1K / LLMCostCompletionPer1K 每 1000 token 单价（美元），
	// 用于报告成本摘要与成本记账；0 = 不计价（报告不出现成本行）。
	LLMCostPromptPer1K     float64
	LLMCostCompletionPer1K float64

	// LLMCacheReadRatio 缓存命中 prompt token 的计价折扣（ARGUS_LLM_COST_CACHE_READ_RATIO）：
	// 0.1 = 缓存按全价 10% 计（DeepSeek/MiMo 前缀缓存常态），缺省 0.1——成本记账把
	// cached token 从全价剔除不再高估；1.0 = 不折扣（与旧版口径一致）。
	LLMCacheReadRatio float64

	// 阶段模型覆盖（P6 分阶段路由）：ARGUS_MODEL_<STAGE> 配模型名，
	// ARGUS_MODEL_<STAGE>_CONTEXT_TOKENS 配该阶段窗口。
	// v3.33.0 起窗口对全部阶段生效：Generator 链（R1/R2/REVIEWER）走 Client
	// fitInput；直调阶段（R3/R35/QA/ROUTER）走 FitModel 两级拟合（原 ctxfit，v3.149.0 起实现归 oagentkit/llm/wrap）（此前直调路径
	// 窗口被忽略并启动期告警——v3.8.0 如实化，现已闭环）。
	// 覆盖阶段继承主 BaseURL/APIKey 与全局降级链（fallback 模型不覆盖）；
	// 未配置的阶段走主模型。STAGE ∈ {R1, R2, R3, R35, REVIEWER, QA, ROUTER}。
	StageModelR1       *StageOverride
	StageModelR2       *StageOverride
	StageModelR3       *StageOverride
	StageModelR35      *StageOverride // R3.5 报告反思（v3.4 reflection）；缺省沿用 R3 模型
	StageModelReviewer *StageOverride
	StageModelQA       *StageOverride
	StageModelRouter   *StageOverride // 评论意图路由分类器（v3.4 router）；快模型即可
	// ReflectRounds R3.5 报告反思的"批判→修订"轮数上限（ARGUS_REFLECTION_ROUNDS）。
	// 0 = 关闭（缺省）；1~3 = 启用（>3 钳制为 3）。开启后每任务多 2~2N 次模型调用。
	ReflectRounds int
	// ReflectEvidence 证据门模式（ARGUS_REFLECTION_EVIDENCE）：
	//   off   = 行为同 v3.4（缺省，不校验 evidence/counterexample）；
	//   soft  = 缺证据强制降为 low + 标注，不剔除、不记 regret；
	//   strict= 缺证据剔除并记 regret（无证据不得发表）。
	// 仅在 ReflectRounds>0 时生效。
	ReflectEvidence string
	// ReactMaxIterations builtin 插件（correctness/security 等）ReAct 循环迭代上限
	// （ARGUS_REACT_MAX_ITERATIONS）。缺省 12（历史行为）；推理型模型在大 MR 上
	// 12 轮可能不够，超限后两次 ReAct 尝试都空转到上限再降级单轮，白白多花数分钟。
	// <2 视为未配置回退默认。仅 toolsHook 非 nil（ReAct 模式）时生效。
	// ⚠️ 不覆盖 requirement R3——其迭代上限走 reactMaxIterations(AC 条数) 派生
	//（base 12 / 封顶 24，无 env），两套上限互不相干（v3.41.0 注释如实化）。
	ReactMaxIterations int
	// ReActStream ReAct/QA 流式增量观测面开关（ARGUS_REACT_STREAM，P3 opt-in，
	// 默认 false；true = agentrun 原生流式经 Pacer 节流发 SSE agent.delta）。
	ReActStream bool
	// DeltaStream agent.delta 分发/授权开关（#67，内嵌提升字段，见 config_delta.go）。
	DeltaStream
	// CompletenessPolicy 完备性裁判策略（ARGUS_COMPLETENESS_POLICY，v3.11.0 G4；
	// 缺省 demote（fail-closed）：任一完备性检查不过时 APPROVE→COMMENT；
	// annotate = 失败项只追加降级注记，不改 verdict（不推荐作合并门禁）。
	CompletenessPolicy string
	// CompletenessRetry 受限补审（ARGUS_COMPLETENESS_RETRY，默认关）：失败插件重试一次。
	CompletenessRetry bool
	// DiffShardReview diff 超预算分片补审（ARGUS_DIFF_SHARD_REVIEW，默认关）：
	// 超出 totalLimit 被排除的文件按分片再跑 R4 审查，findings 合并去重（#221）。
	DiffShardReview bool
	// RegretLearning 模式级后悔学习环（ARGUS_REGRET_LEARNING，默认关闭）。
	// 开启后：Merger 按置信度标注/丢弃 low 条目，R4 注入历史误报模式提示词。
	RegretLearning bool
	// 学习环阈值（design §3.7）。
	RegretMinSamples  int
	RegretSoftFloor   float64
	RegretHardFloor   float64
	RegretInjectFloor float64
	RegretInjectTopN  int
	// DreamInterval 长期记忆整合周期（ARGUS_DREAM_INTERVAL，Go duration；
	// 0=关闭；建议 6h/24h）。仅在 RegretLearning 开启时有意义。
	DreamInterval time.Duration
	// HealthReportInterval 审查健康报告周期（ARGUS_HEALTH_REPORT_INTERVAL，
	// v3.11.0 G5，Go duration；0 = 关闭）。周期聚合学习环状态并经 octopus IM
	// 推送（未配 ARGUS_OCTOPUS_URL 时仅写日志）。建议 168h（周报）。
	HealthReportInterval time.Duration
	// CommentRouter 评论意图路由（ARGUS_COMMENT_ROUTER，默认关闭）：
	// @argus 自由文本评论先分类再分派——review（要求重新审查）建新任务，其余走 Q&A。
	// 显式关键词（"重新审查"等短命令）零分类调用直达；歧义文本才走 LLM 分类。
	CommentRouter bool
	// RouterMinConfidence LLM 意图分类的置信度下限（0~1，默认 0.6）；
	// 低于阈值一律回落 ask（Q&A），宁可多答不误触发重审。
	RouterMinConfidence float64
	// CommentGate 烧预算指令（review/recheck/fix/testgen）的触发者门控
	// （v5.3.0，ARGUS_COMMENT_GATE）："collaborator"（默认）= 仅仓库协作者可触发，
	// 防公开仓路人评论白烧审查预算；"open" = 不限。问答/查询/误报反馈类不受门控。
	CommentGate string
	// LLMRateLimit 全局 LLM 请求速率限制（requests/sec）；0 = 不限速。
	// 配合 LLMRateBurst 使用，token bucket 限速器在 LLM 调用前阻塞等待。
	LLMRateLimit float64
	// LLMRateBurst 限速器突发容量；0 = 默认等于 MaxConcurrentTasks。
	LLMRateBurst int

	// CommentTimeout 单条评论事件（Q&A/重审路由/suppress 指令）的整体超时上界
	//（ARGUS_COMMENT_TIMEOUT，Go duration；默认 10m）。此前 HandleComment 挂
	// 无超时的 Background ctx，单条评论理论可达 30 分钟级且无上界（v3.8.0）。
	CommentTimeout time.Duration
	// CommentConcurrency 评论链路全局并发上限（ARGUS_COMMENT_CONCURRENCY，默认 2）。
	// 此前评论链路无资源闸（对比任务链路有信号量+熔断+预算三重），评论风暴 =
	// 无界 goroutine × 无界 LLM 调用（v3.8.0）。满载时新评论收到"忙"回复。
	CommentConcurrency int
	// TaskMaxRetries failed 任务自动重试上限（ARGUS_TASK_MAX_RETRIES，默认 2；
	// 0 = 禁用）。指数退避 5m×3^attempt（封顶 1h），超限后等待新事件或手工重审。
	TaskMaxRetries int
	// WorkerGrace 停机时 worker 排水宽限（ARGUS_WORKER_GRACE，Go duration；默认 60s）。
	// 与典型任务时长（compliance 600s 级）的匹配由部署方权衡：宽限越长发布打断越少。
	WorkerGrace time.Duration
	// MetricsAuth /metrics 挂 Bearer 鉴权（#106，ARGUS_METRICS_AUTH，默认开——
	// 多租户下指标含各租户负载/用量信息；既有部署显式置 0 回退）。
	// 开启后 prometheus 抓取需带 token（与 APIToken 相同）；内网直抓部署保持关闭。
	MetricsAuth bool

	// PprofAddr/PprofToken 按需性能剖析（D1）：独立监听地址（空=关闭）与可选 Bearer。
	PprofAddr  string
	PprofToken string

	// EvalResultsPath golden 评测结果文件（ARGUS_EVAL_RESULTS_PATH，默认
	// eval/results/latest.json）：eval-real 离线落盘，服务侧周期加载暴露
	// argus_eval_* gauge；文件不存在属常态（该部署未跑过评测），静默跳过。
	EvalResultsPath string

	// WebhookMaxBody Webhook 请求体上限（字节）；默认 1MB。
	// Hertz WithMaxRequestBodySize + Content-Length 双重防护。
	WebhookMaxBody int

	// SinkURL 审查结果上报端点（ARGUS_SINK_URL；非空即启用，push 模型旁路）。
	// 审查完成后向该 URL POST 结果契约（Bearer ARGUS_SINK_TOKEN），供
	// review-service「Argus 审查」页承接展示。上报失败只告警，不阻断审查主流程。
	SinkURL string
	// SinkToken 上报端点的 Bearer 凭证（ARGUS_SINK_TOKEN；与 review-service
	// /api/v1/* 鉴权同源，配置为独立 ingest token）。空 = 不带 Authorization 头。
	SinkToken string

	// SDKCallTimeout 单次 git-platform-sdk 调用的兜底超时（ARGUS_SDK_TIMEOUT）。
	// 入参 ctx 无 deadline 时启用；0 = 默认 120s；负值 = 关闭兜底（调用随 ctx 语义）。
	// 背景：弱网/VPN 下 TCP 连接可能停滞且不触发传输层错误，无超时的调用会永久挂起
	// （v3.5.5 真机实测：poster 总结评论更新在停滞连接上无限等待）。
	SDKCallTimeout time.Duration

	// 任务保留天数（运维加固）：超期已终结任务（done/failed/stale）启动+每日清理。
	// 0 = 永久保留（默认，行为与 v3.0 一致）。
	TaskRetentionDays int

	// Debug 留存阶段产物（R1 spec/R2 摘要/R3 原始输出）到任务记录，GET /tasks/:id 可查。
	Debug bool

	// SkillMode skill 注入模式（ARGUS_SKILL_MODE）：
	//   inject（默认）= 全文拼进 R3 系统提示词（现状，skill 少/小时最优）；
	//   tool          = 决策使用（渐进披露）——提示词只注入可用清单（名称+描述），
	//                   R3 agent 经 use_skill 工具按需加载全文（skill 多/大时用）。
	SkillMode string

	// MCP 闲置连接回收（v0.10.18 连接租约面；默认关闭）。闲置时钟 = 建连/
	// 取工具/探活成功。MaxIdle 必须 ≫ 最大工具超时，否则在飞调用被误回收。
	MCPIdleReapInterval time.Duration // ARGUS_MCP_IDLE_REAP_INTERVAL，检查周期（启用时缺省 5m；⚠️ 仅 MAX_IDLE>0 时生效，单配本项静默无效）
	MCPIdleReapMaxIdle  time.Duration // ARGUS_MCP_IDLE_REAP_MAX_IDLE，闲置阈值（0 = 关闭）

	// MemoryDir 记忆内核库目录（ARGUS_MEMORY_DIR，默认 "memory"）：kernel.db 落此。
	// 周期把低置信模式导出为事实文件，R3 注入索引（感知面）。dream 未启用时
	// 目录保持为空 = 无注入，零开销。
	MemoryDir string

	// RepoGuideOff 关闭仓库级评审规范加载（ARGUS_REPO_GUIDE_OFF=1；默认读取
	// 被评审仓库的 .argus/REVIEW.md @ head 注入 R3/R4，100KB 截断 + 提醒标签转义）。
	RepoGuideOff bool

	// SkillContentCap use_skill 工具全文单次加载上限（ARGUS_SKILL_CONTENT_CAP，
	// 字节；缺省 100_000 与 oagentkit 缺省一致，≤0 = 不限——与 RenderList 的
	// 20K 清单预算构成两级纪律）。
	SkillContentCap int

	// ExternalToolCallLimit 外部 MCP 工具单任务调用上限（ARGUS_EXTERNAL_TOOL_CALL_LIMIT；
	// 缺省 5，v3.41.0 起可配——此前硬编码，破坏性工具可再配低）。≤0 回退 5。
	ExternalToolCallLimit int

	// MemoryIndexBudget 评审记忆索引注入预算（ARGUS_MEMORY_INDEX_BUDGET，rune；
	// 缺省 2000，超限截断注明。≤0 用包内缺省）。
	MemoryIndexBudget int

	// MemoryKernel agent-memory 内核底座（v3.151.0 引入，ARGUS_MEMORY_KERNEL=1）：
	// R3 记忆注入走「八段召回 + MemoryBand 注入防伪」，dream 写侧写内核事实卡
	//（落库前强制脱敏 + 证据链闭合）。v5.0.0 起内核是记忆唯一路径（文件面已
	// 退役），本开关保留为记忆面的总闸——关 = 无记忆注入。库文件固定在
	// <MemoryDir>/kernel.db。
	MemoryKernel bool

	// MemoryFTSTokenize 记忆内核 FTS5 分词器（v5.5.1，am#15 → agent-memory v0.10
	// 选项化）：缺省 trigram——unicode61 不切 CJK，中文连续文本整段成 token，
	// 中文宿主词面召回轨基本失效。存量库切分词器需重建 FTS 虚表（空库直接删
	// kernel.db 重启即可）。
	MemoryFTSTokenize string

	// QAHistoryBudget QA 会话历史注入 token 预算（ARGUS_QA_HISTORY_BUDGET；
	// v3.152.0 harness/budget 压力档压实——到 90% 档先压实后进 prompt。
	// 0 = 缺省 6000，本地估算 ceil(runes/3) 口径）。
	QAHistoryBudget int

	// QAProgTools QA 程序化工具编排（v3.158.0，ARGUS_QA_PTC=1 opt-in）：ask 证据
	// 采集走 harness/ptc（程序合成 + goja 沙箱执行 + 作答两轮 LLM，替代 ReAct
	// 多轮往返）；失败自动回退 ReAct。缺省关。
	QAProgTools bool

	// OTel OTLP 导出配置组（v3.163.0；字段拆至 config_otel.go 的 otelConfig）。
	otelConfig

	// OCR delegate 委托前置（design §2 委托模式；ARGUS_OCR_BIN 非空时启用）：
	// dispatch 前在工作副本执行 `ocr delegate preview/rule`（确定性子命令，OCR 端
	// 零 LLM、零凭证），产物注入 R4 审查提示词。BIN 须为绝对路径（§8 供应链：
	// 运行期只执行配置所指二进制）。任何失败告警降级，不阻断审查。
	OcrBin string
	// OcrTimeout OCR delegate 单条命令硬上限（ARGUS_OCR_TIMEOUT；0 = 默认 90s）。
	OcrTimeout time.Duration
	// OcrHistoryDir OCR delegate 产物留档目录（ARGUS_OCR_HISTORY_DIR；空 = 不留档）。
	// 每次前置把 preview/rule 原始 JSON 与渲染 section 落盘一份，供人工回溯 OCR
	// 原文（argus DB 只存合并后 findings）。deploy 挂到持久卷（/data/ocr-history）。
	OcrHistoryDir string
	// SAST 确定性前置扫描（v3.15.0 P0-3）：gitleaks/semgrep 工作副本扫描，findings 并入 Merger（服务级 env，默认关）。
	SASTGitleaksBin   string        // ARGUS_SAST_GITLEAKS_BIN
	SASTSemgrepBin    string        // ARGUS_SAST_SEMGREP_BIN
	SASTSemgrepConfig string        // ARGUS_SAST_SEMGREP_CONFIG（--config 值）
	SASTTimeout       time.Duration // ARGUS_SAST_TIMEOUT（0 = 120s）
	// Archify 静态架构诊断（#229）：可选外置 code-analysis 前置（ARGUS_ARCHIFY_BIN/ARGUS_ARCHIFY_TIMEOUT；空 = 关闭）。
	ArchifyBin     string        // ARGUS_ARCHIFY_BIN
	ArchifyTimeout time.Duration // ARGUS_ARCHIFY_TIMEOUT（0 = 60s）

	// Codegraph Go AST 符号索引（v3.15.0 P0-1）：工作副本上以 go/parser 建
	// get_symbol/get_references 工具与变更触达符号注入（零 LLM）。
	// 变更不含 Go 文件或无工作副本池时自动跳过。ARGUS_CODEGRAPH=0 关闭。
	Codegraph bool

	// CodeSearch 工作副本全文检索（v3.84.0）：为 R3/R4 审查 agent 挂 search_code
	// 受控 grep 工具——跨文件词法线索（字符串/配置/非 Go 代码），零 LLM、
	// 命中数/单文件/输出三重封顶。无纳入文件或无工作副本池时自动跳过。
	// ARGUS_CODESEARCH=0 关闭。
	CodeSearch bool

	// ImpactView 改动影响面视图（v3.183.0）：分层管线（文件层/import 反向闭包/
	// 符号调用方/测试面/历史共变，零 LLM）产出快照——prompt 段注入 R4、PR 评论
	// 影响段、MCP get_impact、GET /tasks/:id/impact（交互 HTML）四出口共用。
	// 复用 codegraph 索引（codegraph 关闭时自建）。无纳入文件/无工作副本池时
	// 自动跳过。ARGUS_IMPACTVIEW=0 关闭。
	ImpactView bool
	// ImpactCoupling 历史共变扫描深度（v3.183.0，git log commit 数；0 = 默认
	// 100，负数 = 关闭）。工作副本浅历史扫到哪算哪，不主动加深（与 gitdeepen
	// 预算解耦）。ARGUS_IMPACT_COUPLING。
	ImpactCoupling int

	// AuditWebhookURL 审计事件外送端点（v3.137.0，SIEM 对接）：非空时
	// audit.event 日志在本地留痕之外再 POST JSON 一份（旁路，失败只告警）。
	// 字段值经 logredact 打码，外送载荷无明文密钥。
	AuditWebhookURL string
	// AuditWebhookToken 外送端点 Bearer（可选）。
	AuditWebhookToken string

	// APIRateRPM 每 token 的 API 调用速率上限（v3.135.0，ARGUS_API_RATE_RPM，
	// 每分钟请求数；0 = 关闭）。缺省 120：防被盗 token 刷 LLM 成本/刷审查。
	APIRateRPM int

	// CORSAllowOrigins 浏览器跨站来源白名单（#104，ARGUS_CORS_ALLOW_ORIGINS；空=不校验）。
	CORSAllowOrigins []string
	// WebhookRateRPM 每仓库坐标入站限速（#82，ARGUS_WEBHOOK_RATE_RPM，0=关缺省 60，per-repo 桶）。
	WebhookRateRPM int

	// RepoAllowlist 外部入口的仓库白名单（v3.134.0，ARGUS_REPO_ALLOWLIST）：
	// 逗号分隔 "platform:owner/repo"（repo 可用 /* 后缀按前缀放行，如 gitlab:obs/*）。
	// 空 = 不限（向后兼容）；非空时 MCP/TaskAPI/QA/webhook 入站只能触达清单内
	// 仓库——收窄 ci token 泄露半径与「共享平台上的任意仓库 push 即烧预算」面
	// （#82：webhook 原豁免此门，共享平台单 secret 即全平台可投任务）。
	// poller 受信路径不受此门约束（任务源来自本服务配置）。
	RepoAllowlist []string

	// SemSearch 工作副本语义检索（v3.126.0）：为 MCP 挂 search_sem 工具——
	// 结构化摘要 embedding + 进程内余弦，补词法 grep 答不了的「按意图找代码」
	// （哪里处理认证/哪里刷新 token——代码里未必有查询词）。需 ARGUS_EMBEDDING_*
	// 就绪（与知识库共用一套 embedding 配置）；缺省关——embedding 调用有成本，
	// 由部署方显式开启。
	SemSearch bool

	// GraphPrecise 精确调用边档（v5.10.0，ARGUS_GRAPH_PRECISE）：search_sem
	// 符号图邻接/路径面从词法近似升级为 go/types 类型解析级精确边
	// （internal/goedges 全仓类型解析）。需工作副本可编译+依赖可解析
	// （vendor/ 或内部 GOPROXY——沙箱/离线环境注意 vendor 完整性），
	// 不可编译自动降级词法边（per Index 失败闩，不重试）；与 ARGUS_SEMSEARCH
	// 组合生效——SemSearch 未就绪时本档无消费面（仅启动 warn，不报错）。
	GraphPrecise bool

	// EvalReportPath 评测基线报告路径（ARGUS_EVAL_REPORT，#27 质量趋势面数据源）：
	// P2-02 artifact（eval/results/baseline-latest.json）只读投影，/console 渲染
	// 按月 FP 率/漏检率曲线；文件缺位 = 趋势面占位（常态，不构成错误）。
	EvalReportPath string

	// RelatedRepos 跨仓契约快照（v3.90.0）：允许 .reviewagents.yaml related 段
	// 生效——审查时拉取关联仓契约文件注入 R4。服务级总门（仓库声明只是必要
	// 条件）：跨仓读取扩大数据访问面，由部署方显式授权。ARGUS_RELATED_REPOS=1 开。
	RelatedRepos bool

	// TestGen 沙箱验证（v3.22.0）：@argus testgen 产物的工作副本编译验证。
	// 纪律：argus 自身绝不直接执行待审代码——VerifyCmd 是部署方声明的隔离执行
	// 包装命令（模板含 {dir} 占位符，如
	//   "docker run --rm -v {dir}:/w -w /w golang:1.24 go test ./..."
	// ），隔离责任（网络/文件系统/资源限制）在包装命令侧，与 cli 插件 §8 供应链
	// 同构。空 = 关闭（缺省），testgen 回帖保持「未经编译验证」声明。
	TestGenVerifyCmd string
	// FixVerify 沙箱修复验证（v3.74.0）：审查意见 suggested_fix 的工作副本
	// 应用+编译验证，通过者在回帖标「✅ 沙箱验证通过」。空 = 功能停用
	//（findings 保持「未经编译验证」，零行为变更）。
	FixVerifyCmd string
	// FixPush 修复 push 环（v3.74.1，ARGUS_FIX_PUSH 显式 opt-in）：验证通过的
	// 修复建议自动 commit 并推送。默认关闭——bot 写远端分支是信任面决策；
	// 依赖 FixVerifyCmd（没有验证环就没有 push 环）。
	FixPush bool
	// FixPushMode 推送形态：branch=修复分支+PR（缺省）/ direct=直推源分支 /
	// confirm=验证审批后 await_confirm，POST /fix-push/preview→confirm 放行 /
	// 空=关。详见 ARGUS_FIX_PUSH 文档与 runner_fixpush_confirm.go。
	FixPushMode string
	// APITokens 多 token 分级（v3.87.0，ARGUS_API_TOKENS）：逗号分隔的
	// "token:scope" 列表，scope ∈ read|ci|admin（admin ⊇ ci ⊇ read）。旧
	// ARGUS_APITOKEN 等价一条 admin 条目，两者可并存；两者全空 = 🔒 路由
	// 503 fail-closed（语义不变）。
	APITokens []APITokenScope
	// FixDraft 修复 PR 以 Draft 形态创建（Phase 3 红利接入，ARGUS_FIX_DRAFT，
	// 缺省 false=现行为）：ggp#160 写侧落地（v0.138）后可选开启。平台创建面
	// 无 Draft 参数时（gitlab/gitea/forgejo/tencentcode）上游返
	// ErrDraftNotSupported——消费面降级非 Draft 重试（能力诚实：有就用没有回落）。
	// SkipDraft 豁免不需要：isFixBranch 防循环护栏已挡修复 PR 进审查环（入档）。
	FixDraft bool
	// FixAgent @argus fix 修复命令的编码 agent（v3.85.0，ARGUS_FIX_AGENT，空 =
	// 关闭）。值为 acpx agent 名（claude/codex/gemini 族——fixer 需要 workspace-
	// write 沙箱档，无沙箱旗标的 agent 显式拒绝）。修复在隔离沙箱执行，验证走
	// FixVerifyCmd，不自动 push。
	FixAgent string
	// FixTimeout 修复命令 agent 硬上限（ARGUS_FIX_TIMEOUT，0 = 10m）。
	FixTimeout time.Duration
	// FixVerifyTimeout 包装命令硬上限（ARGUS_FIX_VERIFY_TIMEOUT，0 = 3m）。
	FixVerifyTimeout time.Duration
	// TestGenVerifyTimeout 包装命令硬上限（ARGUS_TESTGEN_VERIFY_TIMEOUT，0 = 5m）。
	TestGenVerifyTimeout time.Duration

	// Milvus 向量检索与 Embedding 配置（ARGUS_MILVUS_ADDR 非空时启用）。
	MilvusAddr       string // Milvus 地址，如 "localhost:19530"
	MilvusCollection string // 集合名，默认 "agentkit_knowledge"
	EmbeddingBaseURL string // OpenAI 兼容端点
	EmbeddingAPIKey  string
	EmbeddingModel   string    // 如 text-embedding-3-small / text-embedding-v3
	EmbeddingDim     int       // 向量维度
	SSO              SSOConfig // 企业级 OIDC / GitLab / GitHub OAuth2 单点登录
}
