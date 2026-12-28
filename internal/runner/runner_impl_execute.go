// runner_impl_execute.go —— Runner 任务执行主面与失败收口的包级实现。

package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/oagentkit/guardx/logredact"
	"github.com/oagentkit/llm"
	pkgerrors "github.com/oekit/pkg/errors"
	"github.com/yi-nology/argus/internal/dispatch"
	"github.com/yi-nology/argus/internal/domain"
	"github.com/yi-nology/argus/internal/gakloop"
	"github.com/yi-nology/argus/internal/impactview"
	"github.com/yi-nology/argus/internal/plugin"
	"github.com/yi-nology/argus/internal/progress"
	"github.com/yi-nology/argus/internal/reportmode"
	"github.com/yi-nology/argus/internal/reporttmpl"
	"github.com/yi-nology/argus/internal/reportview"
	"github.com/yi-nology/argus/internal/storage"
	"github.com/yi-nology/argus/internal/toolpool"
	"github.com/yi-nology/argus/internal/workflow/requirement"
)

// Execute 的包级实现（转发壳见原文件）。
func execute(r *Runner, ctx context.Context, taskID string) error {
	task, err := r.Store.GetTask(ctx, taskID)
	if err != nil {
		return fmt.Errorf("runner: 任务 %s 不存在: %w", taskID, err)
	}
	// #366 同进程重领避让：本执行体存活期间登记 taskID，ClaimNextPending 排除
	// 该任务——接管后本进程不会立即重领同一任务，留给其它副本或等旧执行体退场。
	r.Store.BeginTaskExecution(task.ID)
	defer r.Store.EndTaskExecution(task.ID)
	// 租户注入（#84/#88）：任务执行全程（记忆索引/知识检索/副作用/计费）按
	// 任务归属租户走存储谓词与命名空间——ctx 是唯一的贯穿载体。
	ctx = withTaskExecContext(ctx, task)
	// 单任务级工作副本克隆失败短路门：避免 5 个注入点重复退避且把降级显式写进报告。
	ctx = withWorkcopyGate(ctx)
	// 任务级 trace 根（D2）：HTTP 的 X-Trace-Id 是请求级，串不起跨重试的整次
	// 审查。首次执行时铸一次并落库，此后复用——失败重试仍能并回同一条主线。
	ctx = ensureTaskTrace(ctx, r, task)
	// 按仓旋钮单次加载（v3.187.0）：repo_settings 覆盖 → 全局默认，预算闸/
	// 任务预算/diff 上限三处消费全程共用（runner_knobs.go）。
	knobs := r.loadTaskKnobs(ctx, task)
	taskCost := llm.NewCostTracker()
	// 任务级 MCP 调用元数据：随 ctx 流入该任务全部工具调用的 _meta，server 侧
	// 可关联调用来源（哪次评审在调我）；Q&A 等非任务路径无注入。
	ctx = toolpool.WithCallMeta(ctx, map[string]any{
		"task_id": taskID,
		"repo":    task.Owner + "/" + task.Repo,
		"mr":      task.Number,
	})
	// T12 steer 吸收：任务执行全程挂协作中止信号（控制面终止时 fireSteer）。
	// 下游可用 gakloop.IsSteered 区分「被终止/接管」与「用户取消/进程停机」。
	ctx, steerFire := gakloop.Signal(ctx)
	ctx = withSteerFire(ctx, steerFire)
	// #366 执行体自保续期：执行体生命周期内自行续心跳/执行租约，不把续期完全
	// 寄托在 worker 池的在途集合；失租即停，不续死租。
	stopRenew := startExecLeaseRenewer(r, ctx, task)
	defer stopRenew()

	// Budget 闸后创建（Phase1①）：可能仍为 nil（panic 发生在闸前），失败收尾
	// 路径必须 nil 守卫。
	var budget *llm.Budget
	// v3.185.4：任务体统一 panic 出口——上游 queue/worker 的 panic 隔离只记
	// 日志不留终态（心跳过期复位重跑），对确定性 panic 是「复位→再炸」死循环
	// （live 实测：影响面注入 nil map panic 后任务卡 running）；argus 的
	// failed-retry 退避是重试正道，panic 必须经 handleRunFailure 落 failed 终态。
	if err = guardPanic(r.Log, task.ID, func() error {
		// #48 操作员终止：首个检查点放在任何副作用之前（start marker 也会写平台）。
		if cerr := r.checkCancelled(ctx, task); cerr != nil {
			return cerr
		}
		start := time.Now()
		// 审查开始留痕：在 MR 上发一条"审查中"评论，让用户知道 Argus 已接管。
		r.postStartMarker(ctx, task)

		// Phase1①：先闸后建——intercepted 时 Budget 尚未创建（也不需要）。
		// 租户级预算（#93）：profile 的 real_token_budget 覆盖优先——租户
		// 超限只熔断本租户新任务，不再全局株连；0/未配置继承全局标量。
		realBudget := r.Cfg.RealTokenBudget
		if rb := r.Cfg.ProfileFor(task.TenantID).RealTokenBudget; rb > 0 {
			realBudget = rb
		}
		intercepted, granted := r.budgetGate(ctx, task, knobs, realBudget)
		if intercepted {
			return nil
		}
		budget = dispatch.NewTokenBudget(int(granted))
		ctx = r.execContext(ctx, task, budget, taskCost)
		wf := r.wireWorkflow(ctx, task, budget)
		r.publish(progress.EventTaskRunning, task, "", "")

		if rerr := r.run(ctx, task, wf, budget, start, taskCost, knobs); rerr != nil {
			r.handleRunFailure(ctx, task, budget, rerr)
		}
		return nil
	}); err != nil {
		// 守卫唯一上抛 = 任务体 panic：此时 run 已中断，handleRunFailure 未及
		// 执行——在守卫外补一次失败终态（其自身若再炸仅日志，终态缺失由心跳
		// 复位兜底，但确定性 panic 已从「无限复位重炸」变为 failed-retry 退避）
		defer func() {
			if rec := recover(); rec != nil {
				perr := pkgerrors.Recovered(rec).(*pkgerrors.PanicError)
				r.Log.Error("argus.runner.finalize_panic", "task", task.ID,
					"error", perr.Error(), "panic_type", perr.ValueType(), "stack", string(perr.Stack))
			}
		}()
		r.handleRunFailure(ctx, task, budget, err)
		return err
	}
	return nil
}

// run 的包级实现（转发壳见原文件）。
// 阶段拆分防超长函数（原 135 行单体）：早退分派 → 上下文准备 → 工作流执行
// → 报告验证 → 回帖决策。#48 操作员终止检查点（①-⑤）位置与拆分前逐字对齐。
func run(r *Runner, ctx context.Context, task *storage.Task, wf *requirement.Workflow,
	budget *llm.Budget, start time.Time, taskCost *llm.CostTracker, knobs taskKnobs) error {

	// ① 检查点① + 任务类型早退分派（CI 归因/diff 预审不依赖 MR 语义）
	if handled, err := runDispatchEarly(r, ctx, task, budget, start); handled {
		return err
	}
	// ② 检查点② + 上下文准备（平台拉取与 stale 终态写入之前再收一次口）
	pr, rc, diff, stale, err := runPrepare(r, ctx, task, knobs)
	if err != nil || stale {
		return err // stale 终态已落地
	}
	// #304：wireWorkflow 在 prepareContext 之前执行，API/CLI/评论触发任务当时
	// task.HeadSHA 为空 → RepoGuide 取到空串；此处按已解析的 pr.HeadSHA 补拉。
	refreshRepoGuideAfterPrepare(r, ctx, wf, pr)
	// 写作面分支（v3.71.0）：describe/changelog 不进 R 系列审查管线与插件派发，
	// 单步 LLM 写作 → 平台写回，独立收口。
	if task.Kind == domain.TaskKindDescribe || task.Kind == domain.TaskKindChangelog {
		return r.runWriting(ctx, task, pr, diff, budget, start)
	}
	// ③ 装配 + LLM 工作流执行（检查点③④：进入耗时段之前/平台写之前）
	ptask, out, err := runWorkflow(r, ctx, task, wf, pr, rc, diff, budget, knobs)
	if err != nil {
		return err
	}
	// ④ 报告组装 + 回复过滤 + 修复验证环（检查点⑤：不可逆回帖之前）
	rep, filterStats, err := runReportAndVerify(r, ctx, task, pr, ptask, out, taskCost, rc, knobs)
	if err != nil {
		return err
	}
	// ⑤ 回帖决策（dry-run/频次门控/实弹回帖）+ 终态公告
	return runPostAndFinalize(r, ctx, task, pr, out, rep, diff, filterStats, start, knobs)
}

// runDispatchEarly 阶段①：操作员终止检查点①（任何平台写/LLM 调用之前——
// CI 归因与 diff 预审也在其后分派）+ 非 MR 语义任务类型的早退。
// handled=false 表示常规审查任务，继续走 prepareContext。
func runDispatchEarly(r *Runner, ctx context.Context, task *storage.Task, budget *llm.Budget, start time.Time) (bool, error) {
	if err := r.checkCancelled(ctx, task); err != nil {
		return true, err
	}
	// CI 失败归因（v3.71.0）：输入是失败 job 日志而非 diff。
	if task.Kind == domain.TaskKindCIAnalysis {
		return true, r.runCIAnalysis(ctx, task, budget, start)
	}
	// 本地 diff 预审（v3.123.0）：输入是提交方送来的 diff 文本（artifacts）。
	if task.Kind == domain.TaskKindDiffPreview {
		return true, r.runDiffPreview(ctx, task, budget, start)
	}
	return false, nil
}

// runPrepare 阶段②：检查点②（prepareContext 之前——平台拉取与 stale 终态
// 写入之前）+ 上下文准备。stale=true 表示增量审查无新变更、终态已落地。
func runPrepare(r *Runner, ctx context.Context, task *storage.Task, knobs taskKnobs) (
	pr *plugin.PRContext, rc *plugin.RepoConfig, diff *plugin.DiffContext, stale bool, err error) {
	if err := r.checkCancelled(ctx, task); err != nil {
		return nil, nil, nil, false, err
	}
	return r.prepareContext(ctx, task, knobs)
}

// runReportAndVerify 阶段④：组装报告（规模统计/CI 状态/影响面段/行内上限）
// + 仓级回复过滤（级别地板+数量上限只作用渲染/行内出口，静默必须有可见计数）
// + 修复验证环（沙箱应用+编译验证，失败静默降级不阻断主链路）+ 检查点⑤
// （#63 回帖前复查——④与回帖之间隔着报告组装+修复验证环的分钟级窗口）。
func runReportAndVerify(r *Runner, ctx context.Context, task *storage.Task, pr *plugin.PRContext,
	ptask *plugin.Task, out *plugin.WorkflowOutput, taskCost *llm.CostTracker,
	rc *plugin.RepoConfig, knobs taskKnobs) (reportview.Report, replyFilterStats, error) {
	// 组装报告（规模统计/CI 状态/影响面段/行内上限，详见 helper 注释）。
	rep := r.assembleReport(ctx, task, pr, *ptask, out, taskCost, rc, knobs)
	// 仓级回复控制（v8.4.0）：级别地板 + 数量上限只作用渲染/行内出口——
	// out.Merged.Findings 全量仍供修复验证环/学习环/落库消费。统计随报告
	// 尾注透出（v8.4.1：静默必须有可见计数，否则「过滤」等于「丢失」）。
	var filterStats replyFilterStats
	if knobs.findingsCap > 0 || knobs.severityFloor != "" {
		rep.Findings, filterStats = filterFindingsForReply(rep.Findings, knobs.findingsCap, knobs.severityFloor)
		rep.SilencedFloor, rep.SilencedCap, rep.SilenceFloor = filterStats.Floor, filterStats.Cap, knobs.severityFloor
		if dropped := filterStats.Dropped(); dropped > 0 {
			repoRef := task.Owner + "/" + task.Repo
			plugin.ReportFindingsSilenced(ctx, task.Platform, repoRef, "floor", filterStats.Floor)
			plugin.ReportFindingsSilenced(ctx, task.Platform, repoRef, "cap", filterStats.Cap)
			r.Log.Info("argus.runner.reply_findings_filtered", "task", task.ID,
				"repo", repoRef, "dropped", dropped,
				"silenced_floor", filterStats.Floor, "silenced_cap", filterStats.Cap,
				"kept", len(rep.Findings), "cap", knobs.findingsCap, "floor", knobs.severityFloor)
		}
	}
	r.verifyFixes(ctx, task, pr, out)
	if err := r.checkCancelled(ctx, task); err != nil {
		return rep, filterStats, err
	}
	return rep, filterStats, nil
}

// handleRunFailure 的包级实现（转发壳见原文件）。
func handleRunFailure(r *Runner, ctx context.Context, task *storage.Task, budget *llm.Budget, runErr error) {
	// #48 操作员终止：控制面已把任务置 failed（且 next_retry_at=NULL）。runner
	// 不得再写终态（会被 status=running fencing 拒绝，但仍可能扰动公告/指标）、
	// 不公告、不安排重试——只留一行 info 取证。
	if errors.Is(runErr, ErrTaskCancelled) {
		r.Log.Info("argus.runner.task_cancelled_by_operator", "task", task.ID,
			"cause", classifyRunEnd(ctx, runErr),
			"action", "控制面已置 failed，跳过终态写入/公告/重试")
		return
	}
	if handleLeaseLostIfNeeded(r, ctx, task, budget, runErr) {
		return
	}
	if errors.Is(runErr, ErrTaskSuperseded) {
		// 同 PR 已有更晚正式任务接管：提前终止落 stale（不排期重试），避免白跑完整审查。
		used := 0
		if budget != nil {
			used = budget.Used()
		}
		r.Log.Info("argus.runner.task_superseded", "task", task.ID,
			"tokens", used, "action", "同 PR 已有更晚任务接管，提前终止并落 stale")
		_, ferr := finishTask(r, ctx, terminalWrite{
			Task: task, Cause: causeStale,
			FailReason: "结果过期：该 PR 已有更晚创建的任务接管本次审查，已提前终止以节省预算",
			Tokens:     used, Announce: true,
		})
		if ferr != nil {
			r.Log.Warn("argus.runner.finish_failed", "task", task.ID, "error", ferr.Error())
		}
		return
	}
	// #366 运行中被接管后旧执行体的统一收口：下游在途调用可能被 steer 协作中止
	// 吞成 steer/ctx 取消错误（未透出 ErrExecLeaseLost），这里以「执行租约是否
	// 仍归本执行体」兜底判定——失租一律走 exec_lease_lost / finish_fenced 收口，
	// 不再掉进 steered 词表或 ctx.Err 回队分支。
	if leaseLost(r, ctx, task) {
		handleExecLeaseLost(r, ctx, task, budget)
		return
	}
	if ctx.Err() != nil {
		// 停机/接管硬取消（非 OOM）：主动回队 pending 且不消耗 attempt——旧实现
		// 留 running 等心跳过期复位，每次发布打断都递增 attempt，发布频繁时
		// 三次打断即落死信；回队后下次领取走 R1/R2/R4 检查点续审，成本可控。
		cause := classifyRunEnd(ctx, runErr)
		if task != nil && r.Store != nil && r.Store.RunnerID != "" {
			requeued, qerr := storage.RequeueInterruptedTask(
				context.WithoutCancel(ctx), r.Store, task.ID, r.Store.RunnerID, task.ExecEpoch)
			if qerr != nil {
				r.Log.Warn("argus.runner.requeue_failed", "task", task.ID, "error", qerr.Error())
			} else if requeued {
				r.Log.Warn("argus.runner.task_requeued_on_shutdown", "task", task.ID,
					"cause", cause, "action", "已回队 pending（不计 attempt，断点续审）")
				return
			}
		}
		r.Log.Warn("argus.runner.task_cancelled", "task", task.ID,
			"cause", cause,
			"action", "保持 running，待心跳过期重置回 pending")
		return
	}
	// draft 跳过（#138）：终态注明原因，但零外部写——不回 PR 评论、不建 marker
	//（草稿上连「审查终止」通知都不该有），审计走 announce 的 task.finished。
	if errors.Is(runErr, ErrDraftSkipped) {
		skipMsg := logredact.Redact(runErr.Error())
		r.Log.Info("argus.runner.task_draft_skipped", "task", task.ID, "reason", skipMsg)
		used := 0
		if budget != nil {
			used = budget.Used()
		}
		_, ferr := finishTask(r, ctx, terminalWrite{
			Task: task, Cause: causeFailed, FailReason: skipMsg, Tokens: used,
			Announce: true, NoRetry: true,
		})
		if ferr != nil {
			r.Log.Warn("argus.runner.finish_failed", "task", task.ID, "error", ferr.Error())
		}
		return
	}
	errMsg := logredact.Redact(runErr.Error())
	noRetry, userSummary := classifyUserFailure(runErr)
	// cause 字段只在取消/接管分类下有意义（gakloop CauseOK 在此恒为普通失败），
	// 早前记 "cause":"ok" 与 error 同现纯误导（#139）——失败日志以 error 为准。
	r.Log.Error("argus.runner.task_failed", "task", task.ID,
		"no_retry", noRetry, "error", errMsg)
	used := 0
	if budget != nil { // Phase1①：panic 可能发生在 Budget 创建前
		used = budget.Used()
	}
	// PR 侧失败告知（best-effort）：经 AfterWriteLive 仅在未被 fencing 时执行，
	// 防止被接管的僵尸 Worker 覆写新实例的 PR 评论状态。
	updateMarker := func() {
		if cur, gerr := r.Store.GetTask(ctx, task.ID); gerr == nil {
			var body string
			switch {
			case noRetry:
				body = fmt.Sprintf("❌ Argus 审查终止：\n> %s\n\n修复问题后 push 新提交或手动重审即可恢复。\n\n<!-- argus:start task_id=%s -->",
					userSummary, task.ID)
			case r.Cfg.TaskMaxRetries > 0 && cur.Attempt < r.Cfg.TaskMaxRetries:
				body = fmt.Sprintf("⚠️ Argus 审查中断（第 %d 次尝试失败），数分钟后将自动重试。\n> %s\n\n<!-- argus:start task_id=%s -->",
					cur.Attempt, userSummary, task.ID)
			default:
				body = fmt.Sprintf("❌ Argus 审查失败（已尝试 %d 次）：\n> %s\n\npush 新提交可重新触发审查。\n\n<!-- argus:start task_id=%s -->",
					cur.Attempt, userSummary, task.ID)
			}
			r.setStartMarker(ctx, task, body)
		} else {
			r.Log.Warn("argus.runner.fail_notify_skip", "task", task.ID, "error", gerr.Error())
		}
	}
	_, ferr := finishTask(r, ctx, terminalWrite{
		Task: task, Cause: causeFailed, FailReason: errMsg, Tokens: used,
		Announce: true, NoRetry: noRetry, AfterWriteLive: updateMarker,
	})
	if ferr != nil {
		// 写库失败：AfterWriteLive 未执行，按原失败路径补跑 marker 后公告并记指标。
		r.Log.Warn("argus.runner.finish_failed", "task", task.ID, "error", ferr.Error())
		updateMarker()
		r.announceTerminal(ctx, task, storage.StatusFailed, "", nil, errMsg)
		plugin.ReportTaskTotal(ctx, task.Platform, task.Kind, storage.StatusFailed)
	}
}

// applyTaskReportTemplate 的包级实现（转发壳见原文件）。
func applyTaskReportTemplate(r *Runner, ptask *plugin.Task, task *storage.Task,
	rc *plugin.RepoConfig, knobs taskKnobs) {
	if v := ptask.Artifacts[plugin.ArtifactReportTemplate]; !reporttmpl.IsValid(v) {
		if v != "" {
			r.Log.Warn("argus.runner.task_template_invalid", "task", task.ID, "value", v)
		}
		ptask.Artifacts[plugin.ArtifactReportTemplate] = r.resolveReportTemplateChain(rc, knobs)
	}
}

// assembleReport 的包级实现（转发壳见原文件）。
func assembleReport(r *Runner, ctx context.Context, task *storage.Task, pr *plugin.PRContext,
	ptask plugin.Task, out *plugin.WorkflowOutput, taskCost *llm.CostTracker,
	rc *plugin.RepoConfig, knobs taskKnobs) reportview.Report {
	rep := r.buildReport(ctx, task, pr, out, taskCost)
	rep.ReportMode = reportmode.Resolve(knobs.reportMode, r.Cfg.ReportMode)
	// #16 后半批次 4：minImpactRisk 消费——任务风险低于策略下限时 advisory 化
	//（findings 不阻断裁决）；未知风险不触发（防静默漏审）。与 policy.advisory
	// 取或合并进本任务的裁决口径。
	kDec := knobs
	kDec.advisory = knobs.advisory ||
		riskBelowFloor(impactRiskFromArtifacts(ptask.Artifacts), knobs.minImpactRisk)
	rep.Decision = r.buildDecisionReport(ctx, task, pr, out, kDec)
	rep.VerdictText = reportview.VerdictText(out.Rule, countMissingPartial(out.Report))
	rep.Rule = out.Rule
	// v6.11.0 规模统计（analyst 报告头）+ CI 状态（meta 行）：数据就地汇总，
	// 零额外调用（CIStatus 已在 buildPRContext 经 capability 门取好）。
	if ptask.Diff != nil {
		rep.ScaleFiles = len(ptask.Diff.Files)
		for _, f := range ptask.Diff.Files {
			rep.ScaleAdditions += f.Additions
			rep.ScaleDeletions += f.Deletions
		}
	}
	rep.CIStatus = pr.CIStatus
	// 影响面段（v3.183.0）：injectImpactView 产出的快照渲染为评论折叠段
	//（快照已在 ptask.Artifacts，零额外计算；坏 JSON 静默省段——不阻断回帖）。
	if raw := ptask.Artifacts[plugin.ArtifactImpactView]; raw != "" {
		var snap impactview.Snapshot
		if err := json.Unmarshal([]byte(raw), &snap); err == nil {
			rep.ImpactSection = impactview.RenderReportSection(&snap)
			// 交互图路标（v5.6.0 附链接；v5.6.1 任务绑定 share 令牌——MR 评审人
			// 免 API 令牌直开图谱页，secret 空=鉴权关闭时不带参数）。
			if rep.ImpactSection != "" && r.Cfg.PublicURL != "" && len(snap.Nodes) > 0 {
				link := fmt.Sprintf("%s/tasks/%s/impact", r.Cfg.PublicURL, task.ID)
				if tok := impactview.ImpactShareToken(r.Cfg.APIToken, task.TenantID, task.ID); tok != "" {
					link += "?share=" + tok
				}
				// 报告瘦身（2026-12-03）：交互图入口折叠进影响面 details 内部，
				// 不再在报告顶层占独立引用行；长尾括注同步删除。
				const detailsSuffix = "\n</details>\n"
				if strings.HasSuffix(rep.ImpactSection, detailsSuffix) {
					rep.ImpactSection = strings.TrimSuffix(rep.ImpactSection, detailsSuffix) +
						"\n> 🔎 [交互式影响面图](" + link + ")\n</details>\n"
				} else {
					rep.ImpactSection += fmt.Sprintf("\n> 🔎 [交互式影响面图](%s)\n", link)
				}
			}
		}
	}
	// 追溯链段（批 F）：finish 已把 TraceChain 挂 ptask.Artifacts——此处预渲染
	//（纯报告增强零裁决影响；坏 JSON/缺位静默省段不阻断回帖）。
	// 报告瘦身（2026-12-03）：全 implemented 且无断链 = 与上方验收清单零增量，
	// 整段省略；混合态只保留非 implemented 行（implemented 行与清单重复）。
	rep.TraceSection = traceSection(ptask.Artifacts)
	// 仓库级行内评论上限（v3.15.0 review.max_comments；0 = 不限，钳制在 poster）
	rep.MaxInlineComments = rc.Review.MaxComments
	if _, wcFailed := workcopyFailureReason(ctx); wcFailed {
		rep.Degraded = append(rep.Degraded,
			"仓库源码拉取失败，静态安全扫描（SAST）与代码影响面分析已跳过，本轮仅基于 PR Diff 审查")
	}
	return rep
}
