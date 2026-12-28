// runner_run_workflow.go —— 阶段③ runWorkflow（从 runner_impl_execute.go 拆出，
// 过 400 行结构阈值）：插件任务装配 + V12-b Bot 计划注入 + 证据读取面注入 +
// 工作流执行 + regret/检查点收口。

package runner

import (
	"context"
	"errors"
	"sync/atomic"

	"github.com/oagentkit/llm"

	"github.com/yi-nology/argus/internal/plugin"
	"github.com/yi-nology/argus/internal/storage"
	"github.com/yi-nology/argus/internal/workflow/requirement"
)

// runWorkflow 阶段③：插件任务装配 + 证据核验读取面注入 + 检查点③（进入
// LLM 工作流之前——R 系列是耗时最长、token 消耗最大的段）+ 工作流执行 +
// regret 记录 + 检查点④（修复验证环/回帖之前——两者都会产生平台写）。
//
// V13-c：先 buildPluginTask 再解析 Bot/Workflow 计划——影响面快照（impact_view）
// 是 min_impact_risk 风险路由的输入，必须在计划期可见。buildPluginTask 不消费
// 计划产物（Bot 指令/选择集在解析后合并），时序调整不改变执行语义。
func runWorkflow(r *Runner, ctx context.Context, task *storage.Task, wf *requirement.Workflow,
	pr *plugin.PRContext, rc *plugin.RepoConfig, diff *plugin.DiffContext,
	budget *llm.Budget, knobs taskKnobs) (*plugin.Task, *plugin.WorkflowOutput, error) {
	ptask := r.buildPluginTask(ctx, task, pr, rc, diff, wf, knobs)
	// V12-b：仓库绑定 Bot 优先（无绑定返回 nil plan，完全回退既有选择面）。
	knobs, botPlan, err := r.resolveReviewBots(ctx, task, pr, diff, knobs,
		withImpactRisk(impactRiskFromArtifacts(ptask.Artifacts)))
	if err != nil {
		return nil, nil, err
	}
	if botPlan != nil {
		if ptask.Artifacts == nil {
			ptask.Artifacts = map[string]string{}
		}
		for k, v := range botPlan.Artifacts {
			ptask.Artifacts[k] = v
		}
		if len(botPlan.Selections) > 0 || botPlan.Explicit {
			wf.BotSelections = botPlan.Selections
			wf.BotSelectionActive = true
			defer func() {
				wf.BotSelections = nil
				wf.BotSelectionActive = false
			}()
		}
		if botPlan.WorkflowSlug != "" {
			wf.OrchestrationSteps = botPlan.Orchestration
			wf.OrchestrationActive = true
			wf.OrchestrationMaxParallel = botPlan.MaxParallel
			wf.OrchestrationStepTokens = botPlan.StepTokenBudget
			wf.OrchestrationSlug = botPlan.WorkflowSlug
			wf.OrchestrationVersion = botPlan.WorkflowVer
			defer func() {
				wf.OrchestrationSteps = nil
				wf.OrchestrationActive = false
				wf.OrchestrationMaxParallel = 0
				wf.OrchestrationStepTokens = 0
				wf.OrchestrationSlug = ""
				wf.OrchestrationVersion = 0
			}()
		}
	}
	r.applyTaskReportTemplate(&ptask, task, rc, knobs)

	// Phase 2 Evidence v2：证据核验读取面注入（任务期②字段；wf 跨任务复用，
	// Run 返回必清防 stale 泄漏）。pr 非 nil（CI/diff 分支已早退）且有池才注入；
	// 构造失败（无凭证等）保持 nil=集合级降级，不阻断审查。
	if pr != nil && r.WC != nil {
		wf.SourceReader = newWorkcopySourceReader(ctx, r.wcFor(ctx), worktreeKey(pr))
		defer func() { wf.SourceReader = nil }()
		// #209 git_log/git_blame：有工作副本时注入 deepen 回调（浅克隆按需加深）。
		if wf.CodeSearchDir != "" {
			wf.DeepenBase = func(c context.Context, dir string) error {
				return deepenWorkcopyHistory(r, c, pr, dir)
			}
			defer func() { wf.DeepenBase = nil }()
		}
	}

	if err := r.checkCancelled(ctx, task); err != nil {
		return nil, nil, err
	}
	// 阶段级接管检查：PR 推新提交后同 PR 更晚任务已存在时，在进入下一阶段
	// （R2/R3/R4/R5…）前立刻取消本任务 ctx 并提前收口——旧任务不再白跑后续
	// 高成本阶段（线上 !228 旧任务白烧 566 万 tokens）。仅在阶段边界检查，
	// 不打断进行中的单次 LLM 调用；兜底仍由发布前 staleness 门控负责。
	var superseded atomic.Bool
	var leaseLostFlag atomic.Bool
	stageCtx, cancelStage := context.WithCancel(ctx)
	stopWatch := startSupersedeWatch(stageCtx, cancelStage, r, task, &superseded, &leaseLostFlag)
	defer func() {
		stopWatch()
		cancelStage()
	}()
	origStage := wf.OnStage
	wf.OnStage = func(stage string) {
		if origStage != nil {
			origStage(stage)
		}
		if superseded.Load() || leaseLostFlag.Load() {
			return
		}
		if err := r.checkCancelled(ctx, task); err != nil {
			switch {
			case errors.Is(err, ErrExecLeaseLost):
				// #366 运行中被接管：取消阶段 ctx 并带出 ErrExecLeaseLost，
				// 旧执行体统一走 exec_lease_lost / finish_fenced 收口。
				if leaseLostFlag.CompareAndSwap(false, true) {
					cancelStage()
				}
			case errors.Is(err, ErrTaskSuperseded):
				if superseded.CompareAndSwap(false, true) {
					cancelStage()
				}
			}
		}
	}
	defer func() { wf.OnStage = origStage }()

	out, err := runWorkflowByMode(stageCtx, task, wf, &ptask, budget, knobs)
	if leaseLostFlag.Load() {
		return nil, nil, ErrExecLeaseLost
	}
	if superseded.Load() {
		return nil, nil, ErrTaskSuperseded
	}
	if err != nil {
		return nil, nil, err
	}
	if botPlan != nil && out != nil {
		out.BotSummary = botPlan.Summary
	}
	r.recordRegret(ctx, out, pr)

	if err := r.checkCancelled(ctx, task); err != nil {
		return nil, nil, err
	}
	return &ptask, out, nil
}
