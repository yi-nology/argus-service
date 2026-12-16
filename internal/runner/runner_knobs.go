// runner_knobs.go —— 任务级按仓旋钮（v3.187.0）：repo_settings 覆盖 → 全局
// 默认的单次加载与合并。Execute 入口读一次（主键点查，失败降级全局默认——
// 配置面故障不阻断审查，与 loadRepoConfig 同纪律），三个生效值随任务体显式
// 传递（Runner 是共享实例，禁止挂实例字段）。

package runner

import (
	"context"

	"github.com/yi-nology/argus/internal/storage"
)

// taskKnobs 单任务生效旋钮（服务侧 repo_settings 覆盖后的合并结果）。
type taskKnobs struct {
	// monthlyBudget 仓库月度 token 预算闸（budgetGate 配额账；0 = 关）。
	monthlyBudget int
	// taskTokenBudget 单任务 token 预算（budget 初值）。
	taskTokenBudget int
	// maxDiffChars diff 总量上限（prepareContext 增量/全量清洗共用）。
	maxDiffChars int
	// reportTemplate 报告契约模板 admin 层覆盖（v6.11.0；空 = 未设置，落
	// .reviewagents.yaml/env 裁决链）。词表复核在消费端（reporttmpl.IsValid）。
	reportTemplate string
	// reportMode 评审报告模式覆盖（#137；空 = 未设置，落 reportmode.Resolve
	// 链：repo > ARGUS_REPORT_MODE > detailed）。词表复核在 loadTaskKnobs
	// （reportmode.IsValid），非法值告警回退空。
	reportMode string
	// decisionCIPolicy 决策简报 CI 策略（#215；空/display=仅展示，不改变既有
	// 结论；degrade/block 见 runner_decision_ci.go）。词表归 reposettings。
	decisionCIPolicy string
	// commentThrottleMin 回复频次：同 PR 上次审查完成后 N 分钟内的新任务跳过
	// 回帖（报告仍落库，任务 done；0 = 不节流）。
	commentThrottleMin int
	// findingsCap 回复数量：单报告 findings 上限（severity 降序 top N；0 = 不封顶）。
	findingsCap int
	// severityFloor 回复级别：地板以下 findings 静默只留计数（空 = 全报）。
	severityFloor string
	// ocrDelegateEnabled OCR 按仓开关（AND 部署 ARGUS_OCR_BIN；false=跳过 delegate）。
	ocrDelegateEnabled bool
	// effort 审查深度分档（G7；空 = 未设置，采样数落插件 manifest 缺省）。
	// 预算倍率在 loadTaskKnobs 生效（low×0.5/strict×2；adaptive 预算侧见该处
	// 注释）；采样数在 buildPluginTask 按 diff 解析后生效（adaptive 体量自选）。
	effort string
	// reviewExecution 执行模式（V11 B3）：native（默认）/delegated。
	reviewExecution string
	// reviewHarness delegated 模式使用的已装配插件名（空 = 未指定，fail-closed）。
	reviewHarness string
	// advisory ReviewPolicy 绑定层：true=整任务降级 advisory（findings 不阻断
	// 裁决）。层级：实例默认 < 绑定 policy@version < repo_settings KV（#16 后半
	// 批次 4）；repo 无对应热修字段，故只受 policy 单层控制。
	advisory bool
	// minImpactRisk ReviewPolicy 绑定层：任务级影响风险下限（low<medium<high；
	// 空=不限）。与 workflow when.min_impact_risk 分工：when 是步骤路由、本字段
	// 是任务级裁决面输入（设计稿 §五）。
	minImpactRisk string
	// policyAnchor 绑定策略快照锚（slug@version，ReviewPlanSnapshot 冻结语义：
	// 同 head 重试不漂移；空 = 未绑定）。落任务 artifacts 供报告追溯。
	policyAnchor string
}

// loadTaskKnobs 加载并合并：无覆盖行 / 读失败 / 落库值损坏 一律降级全局默认。
func (r *Runner) loadTaskKnobs(ctx context.Context, task *storage.Task) taskKnobs {
	return loadTaskKnobs(r, ctx, task)
}
