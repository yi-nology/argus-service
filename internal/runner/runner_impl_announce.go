// runner_impl_announce.go —— Runner 进度事件与终态播报的包级实现。

package runner

import (
	"context"
	"fmt"
	"github.com/yi-nology/argus/internal/tenant"
	"strings"
	"time"

	"github.com/oagentkit/obs/audit"
	"github.com/yi-nology/argus/internal/domain"
	"github.com/yi-nology/argus/internal/notify"
	"github.com/yi-nology/argus/internal/obs"
	"github.com/yi-nology/argus/internal/plugin"
	"github.com/yi-nology/argus/internal/progress"
	"github.com/yi-nology/argus/internal/storage"
)

// publish 的包级实现（转发壳见原文件）。
func publish(r *Runner, typ string, task *storage.Task, status, verdict string) {
	if r.Bus == nil || task == nil {
		return
	}
	ev := progress.Event{
		Type: typ, TaskID: task.ID, Tenant: task.TenantID, Platform: task.Platform,
		Owner: task.Owner, Repo: task.Repo, Number: task.Number,
		Status: status, Verdict: verdict,
	}
	r.publishOutbox(ev)
}

// publishStage 的包级实现（转发壳见原文件）。
func publishStage(r *Runner, task *storage.Task, stage string) {
	if r.Bus == nil || task == nil {
		return
	}
	r.publishOutbox(progress.Event{
		Type: progress.EventTaskStage, TaskID: task.ID, Tenant: task.TenantID,
		Platform: task.Platform,
		Owner:    task.Owner, Repo: task.Repo, Number: task.Number,
		Stage: stage,
	})
}

// publishOutbox 的包级实现（R5 收编）：状态事件只落 outbox，由实例 fanout 环
// 按 outbox ID 单序发布（SSE 游标回放要求严格递增）；SignalWake 保持本地
// 毫秒级送达。Store 缺失/落库失败退化为直接 Bus 广播（无游标，live-only）。
func publishOutbox(r *Runner, ev progress.Event) {
	ev.ID = progress.NewEventID()
	if r.Store == nil {
		r.Bus.Publish(ev) // 打桩场景无 outbox 面
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ctx = tenant.NewContext(ctx, ev.Tenant) // 事件自带租户（#110：指标按租户归因）
	if _, err := r.Store.AppendOutboxEvent(ctx, ev); err != nil {
		obs.IncrEventDropped(ctx, "outbox_failed")
		r.Log.Warn("argus.events.outbox_append_failed", "event", ev.ID, "type", ev.Type, "error", err.Error())
		r.Bus.Publish(ev) // 降级：本地实时面不因观测面存储失败而中断
		return
	}
	progress.SignalWake()
}

// publishDelta 的包级实现（R5 收编）：
//   - DeltaFanout 开（默认，#67）：本地 Bus 即时（流式增量不等 fanout）+ outbox
//     供他实例回灌；本实例 fanout 按 InstanceID 跳过自己的 delta 行，因此不再
//     需要手写去重环。
//   - DeltaFanout 关（ARGUS_DELTA_FANOUT=0 回滚）：旧 live-only——只发本地 Bus。
//
// delta 不带 OutboxID：流式帧不参与 SSE 游标（重连回放只补状态事件）。
func publishDelta(r *Runner, task *storage.Task, d plugin.AgentDelta) {
	if r.Bus == nil || task == nil {
		return
	}
	ev := progress.Event{
		Type: progress.EventAgentDelta, TaskID: task.ID, Tenant: task.TenantID, Platform: task.Platform,
		Owner: task.Owner, Repo: task.Repo, Number: task.Number,
		AgentPhase: d.Phase, AgentIteration: d.Iteration,
		Delta: d.Text, Seq: d.Seq, Final: d.Final,
	}
	if r.Cfg != nil && !r.Cfg.DeltaFanout {
		r.Bus.Publish(ev)
		return
	}
	ev.ID = progress.NewEventID()
	r.Bus.Publish(ev) // 本地即时（含无 Store 的测试/裸机形态）
	if r.Store == nil {
		return
	}
	writeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	writeCtx = tenant.NewContext(writeCtx, ev.Tenant)
	if _, err := r.Store.AppendOutboxEvent(writeCtx, ev); err != nil {
		obs.IncrEventDropped(writeCtx, "outbox_failed")
		r.Log.Warn("argus.events.outbox_append_failed", "event", ev.ID, "type", ev.Type, "error", err.Error())
		return
	}
	progress.SignalWake()
}

// postStartMarker 的包级实现（转发壳见原文件）。
func postStartMarker(r *Runner, ctx context.Context, task *storage.Task) {
	r.setStartMarker(ctx, task, fmt.Sprintf(
		"🔍 Argus 正在审查中，请稍候…\n\n<!-- argus:start task_id=%s -->",
		task.ID,
	))
}

// setStartMarker 的包级实现（转发壳见原文件）。
// 评测模式（DryRun）、本地 diff 预审与无 PR 坐标任务严禁写入远端评论，
// 防止违反零外部副作用契约或在生产 PR 永久残留“审查中”僵尸评论。
//
// #375：该函数服务首次「审查中」标记、阶段进度更新与完成/失败收口，日志统一
// 改名 progress_marker_*（原名 start_marker_* 名不副实）并统一带 cause 字段
// （失租 = exec_lease_lost，不再让 kernel ErrSteered 文案误导排查）；已协作
// 中止/取消（失租、操作员终止、停机）后直接跳过平台写，避免必然失败的外部
// 请求与 start_marker_failed 派生噪声。
func setStartMarker(r *Runner, ctx context.Context, task *storage.Task, body string) {
	if r.SDK == nil || task == nil || task.DryRun || task.Kind == domain.TaskKindDiffPreview || task.Number == "" {
		return
	}
	if cause := abortCause(ctx); cause != "" {
		r.Log.Info("argus.runner.progress_marker_skipped", "task", task.ID, "cause", cause)
		return
	}
	if comments, err := r.SDK.ListIssueComments(ctx, task.Platform, task.Owner, task.Repo, task.Number); err == nil {
		for i := len(comments) - 1; i >= 0 && i >= len(comments)-50; i-- {
			c := comments[i]
			if c == nil || !strings.Contains(c.Body, "<!-- argus:start task_id=") {
				continue
			}
			if _, uerr := r.SDK.UpdateIssueComment(ctx, task.Platform, task.Owner, task.Repo, task.Number, c.ID, body); uerr != nil {
				r.Log.Warn("argus.runner.progress_marker_update_failed", "task", task.ID,
					"cause", markerFailureCause(ctx), "error", uerr.Error())
			}
			return
		}
	}
	if _, err := r.SDK.CreateIssueComment(ctx, task.Platform, task.Owner, task.Repo, task.Number, body); err != nil {
		r.Log.Warn("argus.runner.progress_marker_failed", "task", task.ID,
			"cause", markerFailureCause(ctx), "error", err.Error())
	}
}

// markerFailureCause 进度标记写入失败时的归类：已取消/中止按 ctx cause 标签
// （如 exec_lease_lost），否则记为 write_failed（平台写失败）。
func markerFailureCause(ctx context.Context) string {
	if cause := abortCause(ctx); cause != "" {
		return cause
	}
	return "write_failed"
}

// announceTerminal 的包级实现（转发壳见原文件）。
func announceTerminal(r *Runner, ctx context.Context, task *storage.Task, status, verdict string, out *plugin.WorkflowOutput, failReason string) {
	r.publish(progress.EventTaskFinished, task, status, verdict)
	// 审计留痕（v3.86.0）：verdict 终态是审查链路的关键可审计动作。
	// 仅在真产出 verdict 时记 verdict.posted——failed/stale 终态此前也发
	// "verdict.posted"（verdict 空串），语义名不副实（#139）；改记 task.finished。
	auditAction := audit.Action("verdict.posted")
	if verdict == "" {
		auditAction = "task.finished"
	}
	r.Audit.Log(auditAction, "task", task.ID, "platform", task.Platform,
		"owner", task.Owner, "repo", task.Repo, "number", task.Number,
		"status", status, "verdict", verdict, "rule", ruleOf(out))
	if r.Notify == nil {
		return
	}
	ev := notify.TaskEvent{
		TaskID: task.ID, Platform: task.Platform, Owner: task.Owner,
		Repo: task.Repo, Number: task.Number, Status: status, Verdict: verdict,
		FailReason: failReason,
	}
	if out != nil {
		ev.Rule = out.Rule
		ev.Tokens = out.Tokens
		ev.Elapsed = out.Elapsed
		if out.Merged != nil {
			ev.Findings = len(out.Merged.Findings)
		}
	}
	r.Notify.NotifyTerminal(ctx, ev)
}
