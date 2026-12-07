package plugin

import (
	"context"
	"time"

	"github.com/oekit/logx"

	"github.com/yi-nology/argus/internal/tenant"
)

// 观测钩子：本包不直接依赖 prometheus，由 obs 包在装配期注入实现（design §10.1）。
// 保持 L4 纯逻辑、可在无指标环境（单测）下运行。
//
// 租户维度（#110）：Hook* 首参 tenant；Report*/Obs* 首参 ctx 并在此用
// tenant.FromContext 提取（nil ctx 回落 default，nil 安全）。提取单源在本包——
// obs 不 import tenant，workflow/dispatch 消费方也无需各自提取。
var (
	// HookTaskTotal 任务终态计数（tenant, platform, kind, status）。
	HookTaskTotal func(tenant, platform, kind, status string)
	// HookStageDuration 阶段耗时（tenant, stage: R1..R5 | plugin:<name> | total）。
	HookStageDuration func(tenant, stage string, d time.Duration)
	// HookPluginDuration 插件耗时。
	HookPluginDuration func(tenant, plugin string, d time.Duration)
	// HookPluginFailure 插件失败计数（含 poster）。
	HookPluginFailure func(tenant, plugin string)
	// HookLLMTokens LLM token 消耗（tenant, stage, model, prompt, completion）——
	// 只做观测，不参与预算判定。prompt/completion 拆分供 obs 记成本
	// （argus_llm_cost_usd_total，单价在 config ARGUS_LLM_COST_*_PER_1K）。
	HookLLMTokens func(tenant, stage, model string, prompt, completion int)
	// HookLLMCache LLM prompt 缓存命中记账（tenant, model, cached, prompt；cached ⊆ prompt）。
	// 前缀缓存命中率 = cached/prompt，命中 token 计价折扣见 Config.CacheReadRatio。
	HookLLMCache func(tenant, model string, cached, prompt int)
	// HookFindings 审查产出分布（tenant, severity, plugin）。
	HookFindings func(tenant, severity, plugin string, n int)
	// HookFindingsByRepo 按仓 findings 趋势（v3.73.0，repo=owner/name，severity）。
	// 试点/企业内部环境 repo 基数可控；公共多租户部署应评估基数。
	HookFindingsByRepo func(tenant, platform, repo, severity string, n int)
	// HookFindingsEvidence 证据等级分布（V12 质量治理：tenant, level E0-E3, status）。
	HookFindingsEvidence func(tenant, level, status string, n int)
	// HookTaskDurationByRepo 按仓任务耗时趋势秒数（tenant, platform, repo, kind）。
	HookTaskDurationByRepo func(tenant, platform, repo, kind string, seconds float64)
	// HookReflectDrop R3.5 证据门 strict 丢弃。
	HookReflectDrop func(tenant, reason string)
	// HookReflectDegrade R3.5 证据门 soft 降级。
	HookReflectDegrade func(tenant, reason string)
	// HookLayerExec 分层执行探针：层被真正走到时 +1（活检；名义存在但零执行 = 告警）。
	HookLayerExec func(tenant, layer string)
	// HookVerdict 裁决分布（tenant, platform, kind, verdict, rule）——R5 真值表命中分布。
	HookVerdict func(tenant, platform, kind, verdict, rule string)
	// HookFenceNeutralized 数据区围栏中和次数（= 检测到注入特征文本的信号量）。
	HookFenceNeutralized func(tenant string, n int)
	// HookPluginSkipped 插件跳过原因分布（circuit/budget/canceled）。
	HookPluginSkipped func(tenant, reason string)
	// HookCommentRoute 评论意图路由分布（route: review|ask, via: keyword|llm|fallback）。
	HookCommentRoute func(tenant, route, via string)
	// HookTaskDeduped 任务创建去重计数（reason: event_id|last_head_sha|in_flight）。
	HookTaskDeduped func(tenant, reason string)
	// HookBestOfN best-of-N 采样结果分布（k/n：full=全部成功、partial=部分成功）。
	HookBestOfN func(tenant, plugin, result string)
	// HookPrintUpsertFailed 指纹写入失败计数（学习/抑制账本的静默丢失信号面：
	// 生产实锤=PG 序列脱敏致新指纹永久 23505，两周无告警无指标）。
	HookPrintUpsertFailed func(tenant string)
	// HookReplyThrottled 回复频次节流命中（tenant, platform, repo）：任务仍
	// done、报告已落库，仅跳过回帖——高值可能意味着窗口配置过宽。
	HookReplyThrottled func(tenant, platform, repo string)
	// HookFindingsSilenced 仓级回复控制静默条数（tenant, platform, repo,
	// reason: floor|cap）——静默量突增意味着地板/上限配置可能吞掉真实问题。
	HookFindingsSilenced func(tenant, platform, repo, reason string, n int)
	// HookAgentLoop 一次 ReAct 运行遥测（v8.6）：label=builtin|qa|r3、
	// status=succeeded|failed|error、attempts=尝试次数（含回喂重试）、
	// rounds/toolCalls=各 attempt 累加、uncertain=未知态工具调用数。
	HookAgentLoop func(tenant, label, status string, attempts, rounds, toolCalls, uncertain int)
	// HookToolCall 单次工具调用遥测（v8.6）：label=builtin|qa|r3、tool 名、
	// status=ok|error、耗时。耗时含工具执行体（不含 pipeline 闸等待）。
	HookToolCall func(tenant, label, tool, status string, d time.Duration)
)

// ctxTenant ctx → tenant label 值（提取单源；tenant.FromContext nil 安全）。
func ctxTenant(ctx context.Context) string { return tenant.FromContext(ctx) }

func ObsPluginDuration(ctx context.Context, name string, d time.Duration) {
	if HookPluginDuration != nil {
		HookPluginDuration(ctxTenant(ctx), name, d)
	}
}

func obsLLMTokens(t, stage, model string, prompt, completion int) {
	if HookLLMTokens != nil {
		HookLLMTokens(t, stage, model, prompt, completion)
	}
}

func ObsFindings(ctx context.Context, severity, name string, n int) {
	if HookFindings != nil && n > 0 {
		HookFindings(ctxTenant(ctx), severity, name, n)
	}
}

// ObsFindingsEvidence 证据等级分布记账（V12 质量治理；level=E0-E3）。
func ObsFindingsEvidence(ctx context.Context, level, status string, n int) {
	if HookFindingsEvidence != nil && n > 0 {
		HookFindingsEvidence(ctxTenant(ctx), level, status, n)
	}
}

// ReportLLMTokens 供 llm 包记账（argus_llm_tokens_total，只观测不判定）。
// prompt/completion 拆分透传（成本记账面）。
func ReportLLMTokens(ctx context.Context, stage, model string, prompt, completion int) {
	if prompt+completion > 0 {
		obsLLMTokens(ctxTenant(ctx), stage, model, prompt, completion)
	}
}

// ReportLLMCache 供 llm 记账回调上报 prompt 缓存命中（model, cached, prompt；cached ⊆ prompt）。
// 前缀缓存命中率 = cached/prompt；cached 只记观测，不影响预算判定。
func ReportLLMCache(ctx context.Context, model string, cached, prompt int) {
	if HookLLMCache != nil && (cached > 0 || prompt > 0) {
		HookLLMCache(ctxTenant(ctx), model, cached, prompt)
	}
}

// ReportPluginFailure 插件失败计数（argus_plugin_failures_total，含 poster 等非插件路径）。
func ReportPluginFailure(ctx context.Context, name string) {
	if HookPluginFailure != nil {
		HookPluginFailure(ctxTenant(ctx), name)
	}
}

// ReportTaskTotal 供 runner 记任务终态。
func ReportTaskTotal(ctx context.Context, platform, kind, status string) {
	if HookTaskTotal != nil {
		HookTaskTotal(ctxTenant(ctx), platform, kind, status)
	}
}

// ReportFindingsByRepo 按仓 findings 埋点（nil 钩子安全）。
func ReportFindingsByRepo(ctx context.Context, platform, repo, severity string, n int) {
	if HookFindingsByRepo != nil {
		HookFindingsByRepo(ctxTenant(ctx), platform, repo, severity, n)
	}
}

// ReportTaskDurationByRepo 按仓耗时埋点（nil 钩子安全）。
func ReportTaskDurationByRepo(ctx context.Context, platform, repo, kind string, seconds float64) {
	if HookTaskDurationByRepo != nil {
		HookTaskDurationByRepo(ctxTenant(ctx), platform, repo, kind, seconds)
	}
}

// HookSlowStage 慢阶段采样（D5）：超阈值时由 obs 留痕（带任务 trace 根）。
// 与 HookStageDuration 分开——指标恒记，日志只记慢的，两者职责不同。
var HookSlowStage func(ctx context.Context, traceID, stage string, d time.Duration)

// ReportStageDuration 供 runner 记阶段耗时。
func ReportStageDuration(ctx context.Context, stage string, d time.Duration) {
	if HookStageDuration != nil {
		HookStageDuration(ctxTenant(ctx), stage, d)
	}
	if HookSlowStage != nil {
		HookSlowStage(ctx, TaskTraceIDFromContext(ctx), stage, d)
	}
}

// ReportReflectDrop R3.5 证据门 strict 丢弃（reason=missing_evidence|missing_counterexample|evidence_path_out_of_scope）。
func ReportReflectDrop(ctx context.Context, reason string) {
	if HookReflectDrop != nil {
		HookReflectDrop(ctxTenant(ctx), reason)
	}
}

// ReportReflectDegrade R3.5 证据门 soft 降级。
func ReportReflectDegrade(ctx context.Context, reason string) {
	if HookReflectDegrade != nil {
		HookReflectDegrade(ctxTenant(ctx), reason)
	}
}

// ReportLayerExec 分层活检：层实际执行时记一次。
// 词表钉死：diffprep | R1 | R2 | R3 | R35 | R4 | R5 | merger | poster。
func ReportLayerExec(ctx context.Context, layer string) {
	if HookLayerExec != nil && layer != "" {
		HookLayerExec(ctxTenant(ctx), layer)
	}
}

// ReportVerdict R5 裁决分布（argus_verdicts_total）。
func ReportVerdict(ctx context.Context, platform, kind, verdict, rule string) {
	if HookVerdict != nil {
		HookVerdict(ctxTenant(ctx), platform, kind, verdict, rule)
	}
}

// ReportFenceNeutralized 围栏中和计数（注入特征信号，argus_fence_neutralized_total）。
func ReportFenceNeutralized(ctx context.Context, n int) {
	if HookFenceNeutralized != nil && n > 0 {
		HookFenceNeutralized(ctxTenant(ctx), n)
	}
}

// ReportPluginSkipped 插件跳过原因（reason 词表：circuit | budget | canceled）。
func ReportPluginSkipped(ctx context.Context, reason string) {
	if HookPluginSkipped != nil && reason != "" {
		HookPluginSkipped(ctxTenant(ctx), reason)
	}
}

// ReportCommentRoute 评论意图路由分布。
func ReportCommentRoute(ctx context.Context, route, via string) {
	if HookCommentRoute != nil {
		HookCommentRoute(ctxTenant(ctx), route, via)
	}
}

// ReportTaskDeduped 任务创建去重（reason 词表：event_id | last_head_sha | in_flight）。
func ReportTaskDeduped(ctx context.Context, reason string) {
	if HookTaskDeduped != nil {
		HookTaskDeduped(ctxTenant(ctx), reason)
	}
}

// ReportBestOfN best-of-N 采样结果分布（result 词表：full | partial）。
func ReportBestOfN(ctx context.Context, name, result string) {
	if HookBestOfN != nil {
		HookBestOfN(ctxTenant(ctx), name, result)
	}
}

// ReportPrintUpsertFailed 指纹写入失败（学习/抑制账本丢失信号）。
func ReportPrintUpsertFailed(ctx context.Context) {
	if HookPrintUpsertFailed != nil {
		HookPrintUpsertFailed(ctxTenant(ctx))
	}
}

// ReportReplyThrottled 回复频次节流命中（v8.5.0）：任务仍 done、仅跳过回帖。
func ReportReplyThrottled(ctx context.Context, platform, repo string) {
	if HookReplyThrottled != nil {
		HookReplyThrottled(ctxTenant(ctx), platform, repo)
	}
}

// ReportFindingsSilenced 仓级回复控制静默条数（v8.5.0）：reason=floor|cap。
func ReportFindingsSilenced(ctx context.Context, platform, repo, reason string, n int) {
	if HookFindingsSilenced != nil && n > 0 {
		HookFindingsSilenced(ctxTenant(ctx), platform, repo, reason, n)
	}
}

// ReportAgentLoop ReAct 运行遥测（v8.6）：轮数/工具调用/未知态/尝试次数。
// label 是消费线（builtin|qa|r3），status 取最后一次 attempt 的终态
// （error=运行错误；其余为 agentloop Result.Status）。
func ReportAgentLoop(ctx context.Context, label, status string, attempts, rounds, toolCalls, uncertain int) {
	if HookAgentLoop != nil {
		HookAgentLoop(ctxTenant(ctx), label, status, attempts, rounds, toolCalls, uncertain)
	}
}

// ReportToolCall 单次工具调用遥测（v8.6）：status 由 err 派生（ok|error）。
func ReportToolCall(ctx context.Context, label, toolName string, d time.Duration, err error) {
	if HookToolCall == nil {
		return
	}
	status := "ok"
	if err != nil {
		status = "error"
	}
	HookToolCall(ctxTenant(ctx), label, toolName, status, d)
}

// Layer 管线阶段词表（单一出处，v3.46.0 契约显式化）。所有跨包消费阶段名之处
// 一律引用此处常量，禁止裸字符串——新增阶段只需在此追加并扩展 StageTimeline：
//   - 指标 label：ReportStageDuration/ReportLayerExec（与告警规则 label 对齐，改值断 Grafana）；
//   - SSE 进度事件：Workflow.onStage；
//   - LLM 阶段路由键：llm.StageRouter 前缀匹配（LayerR1 命中 LayerR1A），模型覆盖/包装同键；
//   - MCP TaskStages 阶段时间线：service 按 StageTimeline 顺序出表。
const (
	LayerDiffprep = "diffprep"
	LayerR1       = "R1"
	LayerR1A      = "R1a" // R1 的分块提炼子阶段（StageRouter 由 LayerR1 前缀命中）
	LayerR2       = "R2"
	LayerR3       = "R3"
	LayerR35      = "R35"
	LayerR4       = "R4"
	LayerR5       = "R5"
	// LayerR4X 分析师综合段（v6.10.0 报告契约模板）：merge 后按仓模板的条件性
	// 附加调用。指标/token 记账 label 用；不进 StageTimeline（时间线是用户可见
	// 审查进度，综合段是模板附加成本不显示进度槽位）。StageRouter 前缀命中
	// LayerR4——R4 模型覆盖/包装对综合段同样生效（刻意：同一审查任务的综合
	// 质量与专家审查同档模型）。
	LayerR4X    = "R4x"
	LayerMerger = "merger"
	LayerPoster = "poster"
)

// StageTimeline 阶段时间线的规范顺序（只读词表，消费方勿改写元素；新增阶段在此追加）。
var StageTimeline = []string{LayerR1, LayerR2, LayerR3, LayerR35, LayerR4, LayerR5}

// ToolTraceLogger 工具轨迹审计日志（**只落长度不落内容**，防敏感代码入库；
// v3.64.0 自两处克隆收口，agentloop 迁移后中立化）。prefix 决定事件名
// （<prefix>.tool_call），kv 为附加固定键值（如 plugin 名）。bytes=结果
// 字节数（无结果轮=0）。旧 agentrun 形态的 tool_call/tool_result 两行合一
// ——执行完一次落账，outcome 维度随事件面退役。log 为 nil 时返回 nil
// 闭包（消费方 nil 安全）。
func ToolTraceLogger(log logx.Logger, prefix string, kv ...any) func(tool string, bytes int) {
	if log == nil {
		return nil
	}
	return func(tool string, bytes int) {
		log.Info(prefix+".tool_call", append(kv, "tool", tool, "bytes", bytes)...)
	}
}
