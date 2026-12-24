// orchestration.go —— V13-a 工作流执行器：按 needs 拓扑分层，层内并发执行
// 单 Harness Bot 步骤；cross_review 步骤读取上游 findings。全部步骤的 outcomes
// 交给既有 Merger/R5（裁决规则不变）。
package requirement

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/oagentkit/guardx/logredact"
	"github.com/oagentkit/llm"
	"github.com/oekit/concurrency/async"

	"github.com/yi-nology/argus/internal/dispatch"
	"github.com/yi-nology/argus/internal/plugin"
)

// OrchestrationStep runner 解析后的单步计划（Bot 已是显式 Selection）。
type OrchestrationStep struct {
	ID         string
	BotSlug    string
	BotVersion int
	Mode       string // review | cross_review
	Needs      []string
	InputFrom  []string
	Selection  dispatch.Selection
	// Delegated 该步 Bot 是 delegated 模式：执行走 Harness 生命周期（Start→
	// Result），并要求 envelope/覆盖/需求基线核验（V13-c）。
	Delegated bool
	// Skipped 条件未命中/上游 required 未执行：保留节点与依赖边，显式跳过，
	// 不再从计划里删除（V13.1；删除会让下游在缺失输入时静默独立执行）。
	Skipped    bool
	SkipReason string
}

// runOrchestration 执行 DAG；返回与步骤配置顺序一致的 sel/outcomes 与摘要。
func (w *Workflow) runOrchestration(ctx context.Context, task plugin.Task, budget *llm.Budget) (
	sel []dispatch.Selection, outcomes []dispatch.Outcome, summaries []plugin.WorkflowStepSummary, notes []string, err error) {
	if w.Dispatcher == nil {
		return nil, nil, nil, nil, fmt.Errorf("workflow: 插件登记簿未装配")
	}
	steps := w.OrchestrationSteps
	layers, err := orchestrationLayers(steps)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	index := make(map[string]int, len(steps))
	for i := range steps {
		index[steps[i].ID] = i
	}
	sel = make([]dispatch.Selection, len(steps))
	outcomes = make([]dispatch.Outcome, len(steps))
	summaries = make([]plugin.WorkflowStepSummary, len(steps))
	ready := make([]bool, len(steps))
	var mu sync.Mutex       // 只保护 notes（map/slice 按 index 写，天然隔离）
	var budgetMu sync.Mutex // 子预算预留分配（任务级额度原子扣减，防并行超发）
	maxParallel := w.OrchestrationMaxParallel
	if maxParallel <= 0 {
		maxParallel = 3
	}
	sem := make(chan struct{}, maxParallel)

	prevFindings := func(inputFrom []string) (string, []string) {
		var missing []string
		var parts []string
		for _, id := range inputFrom {
			i, ok := index[id]
			if !ok || !ready[i] || outcomes[i].Result == nil {
				missing = append(missing, id)
				continue
			}
			findings := outcomes[i].Result.Findings
			if len(findings) == 0 {
				continue
			}
			var b strings.Builder
			fmt.Fprintf(&b, "### 步骤 %s（%s）的审查发现\n", id, steps[i].BotSlug)
			for j, f := range findings {
				if j >= 20 {
					fmt.Fprintf(&b, "- …其余 %d 条省略\n", len(findings)-20)
					break
				}
				comment := strings.TrimSpace(f.Comment)
				if len(comment) > 300 {
					comment = comment[:300] + "…"
				}
				fmt.Fprintf(&b, "- [%s] %s:%d %s\n", strings.ToUpper(f.Severity), f.File, f.Line, comment)
			}
			parts = append(parts, b.String())
		}
		text := strings.Join(parts, "\n")
		if len(text) > 8<<10 {
			text = text[:8<<10] + "\n…（输入已截断）\n"
		}
		return text, missing
	}

	for _, layer := range layers {
		var wg sync.WaitGroup
		for _, id := range layer {
			i := index[id]
			st := steps[i]
			// V13.1：条件未命中/required 上游未执行 = 显式 skipped 节点。保留
			// 依赖边，下游不会在缺失输入时静默独立执行。
			if reason, skip := stepSkipReason(st, index, outcomes); skip {
				summaries[i] = plugin.WorkflowStepSummary{
					ID: st.ID, Bot: st.BotSlug, Version: st.BotVersion, Mode: st.Mode,
					Status: "skipped", Note: logredact.Redact(reason),
				}
				outcomes[i] = dispatch.Outcome{
					Name: "bot:" + st.BotSlug, SkippedReason: reason, ExpectedSkip: true,
				}
				// #286：跳过节点同样要给出 Selection——R5 完备性裁判与 A/B 对比
				// 都会读 s.Reg，零值会让 R5 panic（同 head 重试反复失败）。
				sel[i] = skippedStepSelection(st)
				ready[i] = true
				continue
			}
			wg.Add(1)
			async.GoSafeLabeled("argus.workflow.parallel", func() {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()

				stepTask := cloneTaskForStep(task)
				stepTask.Artifacts[plugin.ArtifactWorkflowSlug] = w.OrchestrationSlug
				stepTask.Artifacts[plugin.ArtifactWorkflowVersion] = fmt.Sprint(w.OrchestrationVersion)
				stepTask.Artifacts["workflow_step"] = st.ID
				if st.Mode == "cross_review" {
					text, missing := prevFindings(st.InputFrom)
					if text != "" {
						stepTask.Artifacts[plugin.ArtifactWorkflowInput] = text
					}
					if len(missing) > 0 {
						mu.Lock()
						notes = append(notes, logredact.Redact(fmt.Sprintf("步骤 %s 的 input_from 缺少产出：%s", st.ID, strings.Join(missing, ","))))
						mu.Unlock()
					}
				}
				// V13-c：步骤级 token 子预算（配置才启用；用量回灌任务级累计器）。
				// 子预算不得超过任务级剩余额度——否则步骤预算会架空任务预算。
				// #290：并行层各步同时启动，必须先预留（原子扣减 in-flight 额度）
				// 再执行，完成后按实际用量结算并归还未用部分；否则同层多步各自
				// 读到同一份 Remaining()，任务预算可被放大 MaxParallel 倍。
				stepBudget := budget
				reserved := 0
				if w.OrchestrationStepTokens > 0 && budget != nil {
					budgetMu.Lock()
					limit := w.OrchestrationStepTokens
					if rem := budget.Remaining(); rem < limit {
						limit = rem
					}
					if limit < 0 {
						limit = 0
					}
					stepBudget = llm.NewBudget(limit)
					if limit > 0 {
						budget.Add(limit) // 预留：in-flight 期间占用任务级额度
						reserved = limit
					}
					budgetMu.Unlock()
				}
				started := time.Now()
				// V13-c 报告成本分解：步骤归因标签（llm.WithUsageLabels 快照语义，
				// 注入即拷贝）——步骤内全部 LLM 调用的 UsageRecord.Labels 携带
				// wf_step/agent，runner 据此把成本记录聚合到步骤（无标签 = 未归因）。
				stepCtx := llm.WithUsageLabels(ctx, map[string]string{
					"wf_step": st.ID, "agent": st.BotSlug,
				})
				var outs []dispatch.Outcome
				var verifyErr error
				if st.Delegated {
					baseline, scope, derr := prepareDelegatedStep(&stepTask, task, st)
					if derr != nil {
						outs = []dispatch.Outcome{{Name: "bot:" + st.BotSlug,
							Manifest: st.Selection.Reg.Manifest, Err: derr}}
					} else {
						outs = w.Dispatcher.RunViaHarness(stepCtx, stepTask,
							[]dispatch.Selection{st.Selection}, stepBudget)
						if len(outs) == 1 {
							verifyErr = verifyDelegatedStep(w, task, baseline, scope, outs[0])
						}
					}
				} else {
					outs = w.Dispatcher.Run(stepCtx, stepTask, []dispatch.Selection{st.Selection}, stepBudget)
				}
				dur := time.Since(started)
				if len(outs) == 0 {
					outs = []dispatch.Outcome{{Name: "bot:" + st.BotSlug, Manifest: st.Selection.Reg.Manifest,
						SkippedReason: "未返回执行结果"}}
				}
				o := outs[0]
				if verifyErr != nil {
					// 基线/覆盖核验失败：保留 findings 供报告呈现，但该步记执行
					// 失败 → 完备性门不允许 APPROVE 白放。
					o.Err = verifyErr
				}
				status := string(o.Status())
				switch {
				case o.SkippedReason != "":
					status = "skipped"
				case status == "":
					status = string(plugin.StatusCompleted)
				}
				if o.Err != nil {
					status = string(plugin.StatusFromError(o.Err))
				}
				findings := 0
				if o.Result != nil {
					findings = len(o.Result.Findings)
				}
				summary := plugin.WorkflowStepSummary{
					ID: st.ID, Bot: st.BotSlug, Version: st.BotVersion, Mode: st.Mode,
					Status: status, Findings: findings, DurationMS: dur.Milliseconds(),
					StartedAtMS: started.UnixMilli(), EndedAtMS: started.Add(dur).UnixMilli(),
					Delegated: st.Delegated,
				}
				if reserved > 0 {
					used := stepBudget.Used()
					summary.TokensUsed = used
					budgetMu.Lock()
					budget.Add(used - reserved) // 结算：释放未用预留，只记实际用量
					budgetMu.Unlock()
				}
				if summary.TokensUsed == 0 && o.Usage != nil && o.Usage.Reported {
					// 未配置步骤预算或适配器未记账时，Harness 自报用量仍可入账。
					summary.TokensUsed = int(o.Usage.InputTokens + o.Usage.OutputTokens)
				}
				if o.SkippedReason != "" {
					summary.Note = logredact.Redact(o.SkippedReason)
				} else if o.Err != nil {
					// #288：插件错误链可能携带带凭证 clone URL/认证头/stderr 原文，
					// 汇总经 result_json 透出，必须与 Outcome.Notes 同源脱敏。
					summary.Note = logredact.Redact(o.Err.Error())
				}
				summaries[i] = summary
				sel[i] = st.Selection
				outcomes[i] = o
				ready[i] = true
			})
		}
		wg.Wait()
	}
	return sel, outcomes, summaries, notes, nil
}

// prepareDelegatedStep 给委派步骤注入 envelope 契约所需 artifact：模式、
// 需求基线（requirement 任务）与 Argus ReviewScope。返回基线与范围供结果核验
// （不信任 Harness 自述）。
func prepareDelegatedStep(stepTask *plugin.Task, task plugin.Task, st OrchestrationStep) (
	*plugin.RequirementSpec, *plugin.ReviewScope, error) {
	mode := delegatedMode(*stepTask)
	stepTask.Artifacts[plugin.ArtifactDelegatedMode] = mode
	var baseline *plugin.RequirementSpec
	if mode == DelegatedModeRequirement {
		baseline = task.Requirement
		if baseline == nil || len(baseline.ACs) == 0 {
			return nil, nil, fmt.Errorf("委派步骤 %s: requirement_review 缺少 Argus 冻结的需求基线", st.ID)
		}
		raw, err := json.Marshal(baseline)
		if err != nil {
			return nil, nil, fmt.Errorf("委派步骤 %s: 需求基线序列化失败: %w", st.ID, err)
		}
		stepTask.Artifacts[plugin.ArtifactRequirementBaseline] = string(raw)
		stepTask.Requirement = baseline
	}
	scope := plugin.BuildReviewScope(*stepTask)
	if scope != nil {
		raw, err := json.Marshal(scope)
		if err != nil {
			return baseline, nil, fmt.Errorf("委派步骤 %s: 审查范围序列化失败: %w", st.ID, err)
		}
		stepTask.Artifacts[plugin.ArtifactReviewScope] = string(raw)
	}
	return baseline, scope, nil
}

// verifyDelegatedStep 委派步骤的确定性核验：需求基线不得被改写、合规报告
// 证据必须落在变更集/可核实（#293）、覆盖必须与 Argus 范围对账。失败返回
// 错误（调用方记该步执行失败，不允许 APPROVE）。
func verifyDelegatedStep(w *Workflow, task plugin.Task, baseline *plugin.RequirementSpec,
	scope *plugin.ReviewScope, o dispatch.Outcome) error {
	if o.Result == nil {
		return nil // 未产出由 plugins_missing 记
	}
	spec, report, _ := delegatedEnvelope([]dispatch.Outcome{o})
	// #293：证据范围核对与基线核验同层——Harness 编造 file:line 证据时把
	// implemented 降级 unverifiable，降级后的报告回写 artifact 进入完备性门。
	if down := enforceDelegatedEvidence(w, report, task); down > 0 && report != nil &&
		o.Result.Artifact != nil {
		if raw, e := json.Marshal(report); e == nil {
			o.Result.Artifact[plugin.ArtifactComplianceReport] = string(raw)
		}
	}
	if baseline != nil {
		if err := verifyBaselineCoverage(baseline, spec, report); err != nil {
			return fmt.Errorf("委派步骤需求基线核验失败: %w", err)
		}
	}
	if scope != nil {
		if err := scope.VerifyCoverage(o.Result.Coverage); err != nil {
			return fmt.Errorf("委派步骤覆盖未通过范围对账: %w", err)
		}
	}
	return nil
}

// orchestrationLayers Kahn 分层（配置顺序稳定）；有环/缺失依赖报错。
func orchestrationLayers(steps []OrchestrationStep) ([][]string, error) {
	index := make(map[string]int, len(steps))
	for i := range steps {
		index[steps[i].ID] = i
	}
	indeg := make([]int, len(steps))
	next := make([][]int, len(steps))
	for i := range steps {
		for _, dep := range steps[i].Needs {
			j, ok := index[dep]
			if !ok {
				return nil, fmt.Errorf("workflow: step %q 依赖不存在 %q", steps[i].ID, dep)
			}
			next[j] = append(next[j], i)
			indeg[i]++
		}
	}
	var layers [][]string
	done := 0
	for done < len(steps) {
		var layer []string
		var idxs []int
		for i := range steps {
			if indeg[i] == 0 {
				layer = append(layer, steps[i].ID)
				idxs = append(idxs, i)
			}
		}
		if len(layer) == 0 {
			return nil, fmt.Errorf("workflow: steps 存在环")
		}
		layers = append(layers, layer)
		for _, i := range idxs {
			indeg[i] = -1
			done++
			for _, nx := range next[i] {
				indeg[nx]--
			}
		}
	}
	return layers, nil
}

// cloneTaskForStep 克隆 Artifacts map（步骤注入不得污染任务/并发样本）。
func cloneTaskForStep(task plugin.Task) plugin.Task {
	m := make(map[string]string, len(task.Artifacts)+8)
	for k, v := range task.Artifacts {
		m[k] = v
	}
	task.Artifacts = m
	return task
}
