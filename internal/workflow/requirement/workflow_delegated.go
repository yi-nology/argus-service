package requirement

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/oagentkit/llm"

	"github.com/yi-nology/argus/internal/dispatch"
	"github.com/yi-nology/argus/internal/obs"
	"github.com/yi-nology/argus/internal/plugin"
)

// artifactInt 读取正整数 artifact（缺失/非法 = 0，沿用 harness 缺省）。
func artifactInt(arts map[string]string, key string) int {
	if arts == nil {
		return 0
	}
	n, err := strconv.Atoi(strings.TrimSpace(arts[key]))
	if err != nil || n <= 0 {
		return 0
	}
	return n
}

// RunDelegated 单 Harness 全量审查（V11 B3-b）。
//
// 与 native 链路的边界：不跑 R1/R2/R3、不 fan-out 多插件；一个 Harness 产出
// findings + status/coverage + 可选 requirement_spec/compliance_report，Argus
// 只保留 R5 确定性裁决与完备性门（裁决规则不变）。
//
// 信任边界：review_harness 必须已装配且启用（Dispatcher.HarnessSelection
// fail-closed）；AC 任务要求 envelope 同时带 R1/R3，缺则任务失败——不允许
// 悄悄跳过需求门。
func (w *Workflow) RunDelegated(ctx context.Context, task plugin.Task, budget *llm.Budget,
	harnessName string) (*plugin.WorkflowOutput, error) {
	start := time.Now()
	task.Budget = budget
	// V13.1：delegated 必须提交覆盖证据，且与 Argus 生成的 ReviewScope 对账。
	w.RequireCoverage = true
	w.llmFailoverBase = obs.LLMFailoverTotal()
	rc := w.loadRepoConfig(ctx, task)
	if task.Artifacts == nil {
		task.Artifacts = map[string]string{}
	}
	if w.Dispatcher == nil {
		return nil, fmt.Errorf("delegated: 插件登记簿未装配")
	}
	sel, err := w.Dispatcher.HarnessSelection(ctx, harnessName)
	if err != nil {
		return nil, fmt.Errorf("delegated: %w", err)
	}
	// V12-b：Bot 执行画像（timeout / max_review_n）由 runner 写 artifacts，
	// 套到 Selection 的 manifest 副本上（不污染 Registry 共享登记）。
	sel = dispatch.WithSelectionOptions(sel,
		artifactInt(task.Artifacts, plugin.ArtifactBotTimeoutSeconds),
		artifactInt(task.Artifacts, plugin.ArtifactBotReviewN))
	selList := []dispatch.Selection{sel}

	// V13.1 需求基线：requirement 任务由 Argus 冻结 AC 后才允许委派；Harness
	// 只能判定，不能定义或改写验收基线（code_review 任务不要求 AC）。
	mode := delegatedMode(task)
	task.Artifacts[plugin.ArtifactDelegatedMode] = mode
	var baseline *plugin.RequirementSpec
	if mode == DelegatedModeRequirement {
		baseline = baselineFromTask(task)
		if baseline == nil {
			if w.LLM == nil {
				return nil, fmt.Errorf("delegated: 需求基线解析不可用（LLM 未装配）")
			}
			parsed, perr := w.ParseRequirement(ctx, task)
			if perr != nil {
				return nil, fmt.Errorf("delegated: 需求基线解析失败: %w", perr)
			}
			baseline = parsed
		}
		baseline = freezeBaseline(baseline)
		if baseline == nil || len(baseline.ACs) == 0 {
			return nil, fmt.Errorf("delegated: requirement_review 缺少 AC 基线（需求源未解析出验收条目，拒绝无基线验收）")
		}
		task.Requirement = baseline
		raw, merr := json.Marshal(baseline)
		if merr != nil {
			return nil, fmt.Errorf("delegated: 需求基线序列化失败: %w", merr)
		}
		task.Artifacts[plugin.ArtifactRequirementBaseline] = string(raw)
		// #292：冻结基线即落 R1 检查点——同任务重试直接复用同一基线，不重复
		// 调 LLM 解析，也保证不同 attempt 的 AC 基线可复现。
		w.checkpointSave(map[string]string{plugin.ArtifactCkptR1Spec: string(raw)})
	}
	// 审查范围在基线冻结后重建（RequiredACs 才完整），供 prompt 的分母约束
	// 与 R5 完备性的独立对账共用。
	if scope := plugin.BuildReviewScope(task); scope != nil {
		raw, serr := json.Marshal(scope)
		if serr != nil {
			return nil, fmt.Errorf("delegated: 审查范围序列化失败: %w", serr)
		}
		task.Artifacts[plugin.ArtifactReviewScope] = string(raw)
	}

	// V13.1：delegated 是 Harness-native 链路——经 Start/Result 生命周期执行
	// （预算/熔断/并发/超时与 native 同源），不再直接下沉 AgentPlugin.Invoke。
	outcomes := w.Dispatcher.RunViaHarness(ctx, task, selList, budget)

	spec, report, summary := delegatedEnvelope(outcomes)
	// #293：evidence 必须落在变更集/可核实，编造证据降级 unverifiable（同 R3
	// 防线 #2）；降级结果回写 artifact 供完备性门与报告消费。
	if down := enforceDelegatedEvidence(w, report, task); down > 0 &&
		len(outcomes) == 1 && outcomes[0].Result != nil && outcomes[0].Result.Artifact != nil {
		if raw, e := json.Marshal(report); e == nil {
			outcomes[0].Result.Artifact[plugin.ArtifactComplianceReport] = string(raw)
		}
	}
	if mode == DelegatedModeRequirement {
		if err := verifyBaselineCoverage(baseline, spec, report); err != nil {
			return nil, fmt.Errorf("delegated: 需求基线核验失败: %w", err)
		}
	}
	// Harness 自报用量落 artifact（审计/成本账本；Reported=false 不补零）。
	if len(outcomes) == 1 && outcomes[0].Usage != nil {
		if raw, uerr := json.Marshal(outcomes[0].Usage); uerr == nil {
			task.Artifacts[plugin.ArtifactHarnessUsage] = string(raw)
		}
	}
	if strings.TrimSpace(summary) == "" {
		// delegated 不跑 R2：给一个中性摘要位，避免 mergeAndReflect 把「R2 失败」写进降级说明。
		summary = "delegated 执行（" + harnessName + "）"
	}
	task.Artifacts[plugin.ArtifactChangeSummary] = summary

	out, err := finishWithOutcomes(w, ctx, task, budget, rc, start, spec, report, summary,
		selList, outcomes, nil, nil, nil)
	if err != nil {
		return nil, err
	}
	out.ExecutionMode = "delegated"
	out.Harness = harnessName
	return out, nil
}

// delegatedEnvelope 从单 outcome 的 Artifact 解析 R1/R3 与摘要；解析失败返回 nil
// （调用方按 AC 门 fail-closed），不猜、不补。
func delegatedEnvelope(outcomes []dispatch.Outcome) (*plugin.RequirementSpec, *plugin.ComplianceReport, string) {
	if len(outcomes) != 1 || outcomes[0].Result == nil {
		return nil, nil, ""
	}
	res := outcomes[0].Result
	var spec *plugin.RequirementSpec
	if raw := strings.TrimSpace(res.Artifact[plugin.ArtifactRequirementSpec]); raw != "" {
		var s plugin.RequirementSpec
		if json.Unmarshal([]byte(raw), &s) == nil {
			spec = &s
		}
	}
	var report *plugin.ComplianceReport
	if raw := strings.TrimSpace(res.Artifact[plugin.ArtifactComplianceReport]); raw != "" {
		var r plugin.ComplianceReport
		if json.Unmarshal([]byte(raw), &r) == nil {
			report = &r
		}
	}
	return spec, report, strings.TrimSpace(res.Artifact[plugin.ArtifactHarnessSummary])
}
