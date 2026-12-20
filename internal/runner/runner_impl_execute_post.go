// runner_impl_execute_post.go —— run 阶段⑤：回帖决策与终态公告
// （转发壳与前四阶段在 runner_impl_execute.go）。
package runner

import (
	"context"
	"fmt"
	"time"

	"github.com/yi-nology/argus/internal/plugin"
	"github.com/yi-nology/argus/internal/poster"
	"github.com/yi-nology/argus/internal/reportview"
	"github.com/yi-nology/argus/internal/storage"
)

// runPostAndFinalize 阶段⑤：回帖决策与终态公告——评测模式（G6）零外部副作用
// / 仓级回复频次门控跳过 / 实弹回帖（staleness 门控在 poster 内）。
func runPostAndFinalize(r *Runner, ctx context.Context, task *storage.Task, pr *plugin.PRContext,
	out *plugin.WorkflowOutput, rep reportview.Report, diff *plugin.DiffContext,
	filterStats replyFilterStats, start time.Time, knobs taskKnobs) error {
	// 评测模式（G6）：分析照跑、结果照存，但**不回帖、不施加任何外部副作用**。
	if task.DryRun {
		r.Log.Info("argus.runner.dry_run_skip_post", "task", task.ID,
			"reason", "评测模式：只分析不回帖，无外部副作用")
		r.Audit.Log("task.dry_run", "task", task.ID, "repo", task.Owner+"/"+task.Repo)
		r.recordReplyOutcome(ctx, task, storage.ReplyStateDryRun, filterStats)
		return r.finalizeAndAnnounce(ctx, task, pr, out, &poster.Result{}, rep, diff, start)
	}
	// 仓级回复频次门控（v8.4.0）：窗口内跳过整轮回帖——任务照常 done。
	if r.replyThrottled(ctx, task, knobs) {
		plugin.ReportReplyThrottled(ctx, task.Platform, task.Owner+"/"+task.Repo)
		r.Log.Info("argus.runner.reply_throttled", "task", task.ID,
			"repo", task.Owner+"/"+task.Repo, "window_min", knobs.commentThrottleMin,
			"reason", "同 PR 窗口内已回复过，本轮跳过回帖")
		r.Audit.Log("reply.throttled", "task", task.ID, "repo",
			task.Owner+"/"+task.Repo, "window_min", knobs.commentThrottleMin)
		r.recordReplyOutcome(ctx, task, storage.ReplyStateThrottled, filterStats)
		return r.finalizeAndAnnounce(ctx, task, pr, out, &poster.Result{}, rep, diff, start)
	}
	// 回帖（staleness 门控在 poster 内）。
	res, err := r.Poster.Post(ctx, task, *pr, diff, out.Verdict, rep)
	// 活检：回帖层是否被真正调用（成功/失败/stale 都算执行过）
	plugin.ReportLayerExec(ctx, plugin.LayerPoster)
	if err != nil {
		// 回帖最终失败 → task=failed + {plugin=poster} 计数（§10.2）
		plugin.ReportPluginFailure(ctx, "poster")
		return fmt.Errorf("回帖失败: %w", err)
	}
	if res != nil && len(res.Degraded) > len(rep.Degraded) {
		rep.Degraded = res.Degraded
	}
	// 回帖结果如实记账（v9.9.1）：stale=结果过期未回帖，不得记 posted——
	// 否则详情页出现「已过期 + 已回帖」自相矛盾（20 环境 t-527b0822 实测抓获）。
	replyState := storage.ReplyStatePosted
	if res != nil && res.Stale {
		replyState = storage.ReplyStateStale
	}
	r.recordReplyOutcome(ctx, task, replyState, filterStats)
	return r.finalizeAndAnnounce(ctx, task, pr, out, res, rep, diff, start)
}
