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
	outcomes := w.Dispatcher.Run(ctx, task, selList, budget)

	spec, report, summary := delegatedEnvelope(outcomes)
	if task.Requirement != nil && len(task.Requirement.ACs) > 0 {
		if spec == nil || report == nil {
			return nil, fmt.Errorf("delegated: AC 任务要求 envelope 同时提供 requirement_spec 与 compliance_report（harness=%s）", harnessName)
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
