// workflow_impl_r4.go —— Workflow.R4 专家委派与逐插件检查点的包级实现。

package requirement

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/oagentkit/llm"
	"github.com/yi-nology/argus/internal/dispatch"
	"github.com/yi-nology/argus/internal/plugin"
)

// dispatchR4 的包级实现（转发壳见原文件）。
func dispatchR4(w *Workflow, ctx context.Context, task plugin.Task, budget *llm.Budget,
	rc *plugin.RepoConfig, changedFiles, skills []string) (sel []dispatch.Selection,
	outcomes []dispatch.Outcome, pruned, retryNotes, mutexNotes []string) {

	stageStart := time.Now()
	w.onStage(plugin.LayerR4)

	// V13-a：工作流编排优先（拓扑分层执行；跳过 SelectCtx/互斥/checkpoint 回流）。
	// #287：编排只替换「执行体」，R4 收尾治理（分片补审/SAST 并入/受限补审/
	// 指标上报）与常规 fan-out 走同一段 finishR4Governance，不得提前 return。
	if w.OrchestrationActive {
		sel, outcomes, summaries, notes, oerr := w.runOrchestration(ctx, task, budget)
		w.orchestrationRun = &plugin.WorkflowRunSummary{
			Slug: w.OrchestrationSlug, Version: w.OrchestrationVersion, Steps: summaries,
		}
		if oerr != nil {
			outcomes = append(outcomes, dispatch.Outcome{Name: "workflow", Err: oerr})
		}
		execSel := orchestrationExecSelections(w.OrchestrationSteps, sel, outcomes)
		outcomes, retryNotes = finishR4Governance(ctx, w, task, budget, sel, execSel, outcomes, stageStart)
		return sel, outcomes, nil, retryNotes, notes
	}

	// R4：确定性路由 → 技能互斥收口（#OCR 适配）→ 同任务重试回流（v3.154.0）
	// → 预算裁剪 → fan-out
	if w.BotSelectionActive {
		// V12-b：仓库显式绑定 Bot——选择集由 runner 按 binding 解析，跳过
		// SelectCtx 与互斥（Bot 是显式配置，不应被技能互斥静默压制）。
		// 显式空集（绑定存在但 triggers 全不命中）同样不回退 SelectCtx。
		sel = append([]dispatch.Selection(nil), w.BotSelections...)
	} else {
		sel = w.Dispatcher.SelectCtx(ctx, &task.PR, changedFiles, skills, rc)
		// 互斥先行于 checkpoint 回流：被压制插件的旧产物也不该复活（配置未变时
		// 裁决确定性同果；配置变了以新裁决为准）。
		sel, mutexNotes = w.Dispatcher.ApplyMutex(sel)
	}
	// 逐插件 checkpoint 回流：命中 ckpt_r4/<plugin> 的插件直接复用产物——
	// 进程崩溃/发布打断后的同任务重试不再整批重跑（R4 是 LLM 主体成本）。
	// 复用产物并入 outcomes（视为已执行），执行集只含未命中插件。
	execSel, restoredSel, restored := restoreR4Outcomes(task.Artifacts, sel)
	if len(restored) > 0 {
		w.Log.Info("argus.r4.ckpt_reuse", "restored", len(restored), "total", len(sel))
	}
	execSel, pruned = w.Dispatcher.PruneByBudget(execSel, budget)
	outcomes = append(outcomes, restored...)
	outcomes = append(outcomes, w.Dispatcher.RunWithHook(ctx, task, execSel, budget, w.r4CkptHook)...)
	// sel 返回口径 = 覆盖全集（复用 + 本轮执行保留），G4 完备性裁判据此判覆盖
	sel = append(restoredSel, execSel...)
	// v3.4 编队共识模式：consensus 编队不进 fan-out（Select 已排除），在
	// fan-out 后单独召集——成员黑板互看、共识收敛，产出按成员归属进 Merger。
	for _, sq := range w.Dispatcher.ConsensusSquads(&task.PR, changedFiles) {
		outcomes = append(outcomes, w.Dispatcher.RunConsensus(ctx, task, sq, budget)...)
	}
	outcomes, retryNotes = finishR4Governance(ctx, w, task, budget, sel, execSel, outcomes, stageStart)
	return sel, outcomes, pruned, retryNotes, mutexNotes
}

// finishR4Governance R4 收尾治理（常规 fan-out 与 V13 编排共用，#287）：
//   - #221 分片补审（ARGUS_DIFF_SHARD_REVIEW）：超预算被排除的文件分片补审，
//     findings 合并回主 Merger（默认关零副作用）；
//   - SAST 确定性前置（v3.15.0）：产出并入合并（密钥泄漏等确定性结论可直接
//     驱动 R5.2 一票否决）；零 LLM；
//   - G4 受限补审（opt-in）：可恢复失败的插件在剩余预算内重试一次（v3.11.0）；
//   - 阶段耗时/执行指标上报。
//
// execSel 为参与补审/重试的可执行选择集（编排分支只取实际执行的 native 步骤）。
func finishR4Governance(ctx context.Context, w *Workflow, task plugin.Task, budget *llm.Budget,
	sel, execSel []dispatch.Selection, outcomes []dispatch.Outcome, stageStart time.Time) ([]dispatch.Outcome, []string) {
	if shardOuts, _ := w.diffShardReview(ctx, task, execSel, budget); len(shardOuts) > 0 {
		outcomes = append(outcomes, shardOuts...)
	}
	if len(w.SASTOutcomes) > 0 {
		outcomes = append(w.SASTOutcomes, outcomes...)
	}
	var retryNotes []string
	if w.CompletenessRetry {
		outcomes, retryNotes = w.retryFailedPlugins(ctx, task, budget, sel, outcomes)
	}
	plugin.ReportStageDuration(ctx, plugin.LayerR4, time.Since(stageStart))
	plugin.ReportLayerExec(ctx, plugin.LayerR4)
	return outcomes, retryNotes
}

// orchestrationExecSelections 从编排结果提取可参与 native 补审/受限重试的
// 选择集：跳过/未执行与 delegated 步骤不参与（delegated 只能走 Harness 生命
// 周期）；同名 Bot 去重（同一插件多步只补审/重试一次）。
func orchestrationExecSelections(steps []OrchestrationStep, sel []dispatch.Selection,
	outcomes []dispatch.Outcome) []dispatch.Selection {
	seen := make(map[string]bool, len(sel))
	out := make([]dispatch.Selection, 0, len(sel))
	for i, st := range steps {
		if st.Skipped || st.Delegated || i >= len(sel) || sel[i].Reg == nil {
			continue
		}
		if i < len(outcomes) && (outcomes[i].ExpectedSkip || outcomes[i].SkippedReason != "") {
			continue
		}
		name := sel[i].Reg.Manifest.Name
		if seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, sel[i])
	}
	return out
}

// retryFailedPlugins 的包级实现（转发壳见原文件）。
func retryFailedPlugins(w *Workflow, ctx context.Context, task plugin.Task, budget *llm.Budget,
	sel []dispatch.Selection, outcomes []dispatch.Outcome) ([]dispatch.Outcome, []string) {

	selByName := make(map[string]dispatch.Selection, len(sel))
	for _, s := range sel {
		if s.Reg == nil {
			continue // #286：零值 Selection 不得使受限补审 nil 解引用
		}
		selByName[s.Reg.Manifest.Name] = s
	}
	var retrySel []dispatch.Selection
	var skipped []string
	for _, o := range outcomes {
		if o.Err != nil && o.SkippedReason == "" {
			if !isRetryablePluginFailure(o.Err) {
				skipped = append(skipped, fmt.Sprintf("受限补审：%s 跳过重试（%s）", o.Name, retrySkipReason(o.Err)))
				continue
			}
			if s, ok := selByName[o.Name]; ok {
				retrySel = append(retrySel, s)
			}
		}
	}
	if len(retrySel) == 0 {
		return outcomes, skipped
	}
	if ok, reason := retryBudgetOK(budget); !ok {
		return outcomes, append(skipped, "受限补审跳过："+reason)
	}
	names := make([]string, 0, len(retrySel))
	for _, s := range retrySel {
		names = append(names, s.Reg.Manifest.Name)
	}
	w.Log.Info("argus.completeness.retry", "plugins", strings.Join(names, ","))
	retried := w.Dispatcher.Run(ctx, task, retrySel, budget)
	retryByName := make(map[string]dispatch.Outcome, len(retried))
	for _, o := range retried {
		retryByName[o.Name] = o
	}
	notes := skipped
	for i := range outcomes {
		o := &outcomes[i]
		if o.Err == nil || o.SkippedReason != "" {
			continue
		}
		r, ok := retryByName[o.Name]
		if !ok {
			continue
		}
		switch {
		case r.Err == nil && r.SkippedReason == "":
			notes = append(notes, fmt.Sprintf("受限补审：%s 重试成功（原执行失败）", o.Name))
			o.Result, o.Err, o.Duration, o.Manifest, o.SkippedReason = r.Result, nil, r.Duration, r.Manifest, ""
		case r.SkippedReason != "":
			notes = append(notes, fmt.Sprintf("受限补审：%s 重试被跳过（%s）", o.Name, r.SkippedReason))
		default:
			notes = append(notes, fmt.Sprintf("受限补审：%s 重试仍失败", o.Name))
		}
	}
	return outcomes, notes
}

// r4CkptHook 的包级实现（转发壳见原文件）。
func r4CkptHook(w *Workflow, o dispatch.Outcome) {
	if o.Result == nil {
		return
	}
	b, err := json.Marshal(o.Result)
	if err != nil {
		return
	}
	w.ckptMu.Lock()
	defer w.ckptMu.Unlock()
	w.checkpointSave(map[string]string{plugin.ArtifactCkptR4Prefix + o.Name: string(b)})
}
