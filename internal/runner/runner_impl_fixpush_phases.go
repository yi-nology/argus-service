// runner_impl_fixpush_phases.go —— pushVerifiedFixes 的阶段助手
// （守卫/清场应用/副作用闸；转发壳与编排在 runner_impl_fixpush.go）。
package runner

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/oagentkit/guardx/logredact"
	"github.com/oekit/concurrency/async"

	"github.com/yi-nology/argus/internal/domain"
	"github.com/yi-nology/argus/internal/effect"
	"github.com/yi-nology/argus/internal/fixverifier"
	"github.com/yi-nology/argus/internal/obs"
	"github.com/yi-nology/argus/internal/plugin"
	"github.com/yi-nology/argus/internal/storage"
	"github.com/yi-nology/argus/internal/tenant"
)

// pushPrecheck 阶段①：ctx 取消（服务停机/任务超时传导）或任务已被复位换主
// （stale 重跑——ResetRunningToPending 把 running 打回 pending 后新执行体接管，
// 旧执行体尾部推送=僵尸写）→ 放弃并落 skipped_stale。
// stale 守卫豁免 confirm（T4 两阶段，v8.8.5 实弹抓获）：操作员绑定
// expected_remote_head 后同步推送，此刻任务早已 done（评审环结束），
// await_confirm 就是本路径的合法前提——直判非 running 会把每次 confirm
// 误杀成 skipped_stale。僵尸写防线由 confirm 侧 head 绑定 + 远端 TOCTOU +
// 副作用闸承担；direct/branch 的异步尾部推送仍要求 running。
func pushPrecheck(r *Runner, ctx context.Context, task *storage.Task, mode string) bool {
	if ctx.Err() != nil {
		// 原 ctx 已取消，用脱离取消信号的有界上下文落 skipped_stale，避免 DB 写入被立即取消丢状态。
		statusCtx, cancel := async.DetachedWithTimeout(ctx, 5*time.Second)
		defer cancel()
		r.setFixStatus(statusCtx, task, "skipped_stale", "ctx 取消")
		return false
	}
	if cur, err := r.Store.GetTask(ctx, task.ID); err == nil &&
		cur.Status != storage.StatusRunning &&
		cur.FixStatus != "await_confirm" {
		r.setFixStatus(ctx, task, "skipped_stale",
			"任务已非 running（stale 重跑/外部改态），放弃推送")
		return false
	}
	return true
}

// pushCleanAndApply 阶段②：先清场再应用（v3.75.3）——工作副本可能有前轮残留
// （Apply 中途失败/push 失败未回滚）与 Verify 期包装命令产物（go build 二进制/
// coverage），git add -A 会把这些一并推到作者分支。reset --hard + clean -fd
// 把树恢复到 checkout 态；Apply 的修改随后写入。#61 组合补丁最终验证：
// 逐条通过 ≠ 组合可构建——Apply 后对组合树整体跑一次包装命令 + diff 范围校验，
// 任一失败不 commit/push（含清场还原）。返回 (实际写入文件, 是否继续)。
func pushCleanAndApply(r *Runner, ctx context.Context, task *storage.Task,
	dir, mode, headSHA string, findings []domain.Finding) (map[string]bool, bool) {
	// #307：reset 以 PR head 为基准——裸 reset --hard 会停在上一轮残留的 fix 提交上，
	// 同 key 复用的工作副本继续携带污染树。
	resetArgs := []string{"-C", dir, "reset", "--hard"}
	if headSHA != "" {
		resetArgs = append(resetArgs, headSHA)
	}
	for _, cleanup := range [][]string{
		resetArgs,
		{"-C", dir, "clean", "-fd"},
	} {
		if code, stderr, ok := r.gitRun(ctx, dir, cleanup); !ok {
			r.Log.Warn("argus.runner.fix_clean_failed", "task", task.ID,
				"step", cleanup[2], "code", code, "stderr", logredact.Redact(stderr))
			obs.IncrFixPush(ctx, mode, "clean_failed")
			// #306：清场失败必须落终态（pushing 会让 confirm 误报成功）。
			r.setFixStatus(ctx, task, "push_failed", "clean_failed: "+cleanup[2])
			return nil, false
		}
	}
	written, err := fixverifier.Apply(ctx, dir, findings)
	if err != nil {
		r.Log.Warn("argus.runner.fix_apply_failed", "task", task.ID, "error", err.Error())
		obs.IncrFixPush(ctx, mode, "apply_failed")
		r.setFixStatus(ctx, task, "push_failed", "apply_failed")
		return nil, false
	}
	if !combinedVerifyOK(r, ctx, task, dir, mode, written) {
		return nil, false
	}
	return written, true
}

// pushViaEffect 阶段③：步骤装配 + C1 副作用闸（同一 task+head+mode 的推送
// 至多一次）。Apply 内的失败照旧落 push_failed 并清场；闸的「禁止重试」错误
// 只记日志（状态已由 Apply 落账），绝不能再跑一遍 git 命令。#62：branch 形态
// 的远端态读取+归属校验+CAS 计划放 Prepare 阶段（闸内、施加前，失败=未施加
// 任何副作用——拒绝覆盖人工提交不得把 Key 打成「结果未知」，kernel Abandon 语义）。
// 返回 (目标分支, 是否 replay, 是否继续收尾)。
func pushViaEffect(r *Runner, ctx context.Context, task *storage.Task, pr *plugin.PRContext,
	dir, mode string, written map[string]bool, verified int) (string, bool, bool) {
	target := pr.HeadBranch
	if branchFormMode(mode) {
		target = fixBranchName(pr)
	}
	// 只 add Apply 实际写入的文件——包装命令产生的未跟踪产物绝不进 commit。
	addArgs := append([]string{"-C", dir, "add", "--"}, slices.Sorted(maps.Keys(written))...)
	msg := fmt.Sprintf("fix(argus): 应用 %d 条沙箱验证通过的审查修复\n\nTask: %s\nPR: %s/%s#%s\n\n"+
		"由 argus 修复验证环自动生成（ARGUS_FIX_PUSH=%s）；每条修改已在隔离沙箱逐条验证，组合补丁已通过整体构建验证。如需回退请 revert 本提交。",
		verified, task.ID, pr.Owner, pr.Repo, pr.Number, mode)
	// 写凭证注入（#66）：push 走 WriteToken||Token 的 extraheader——经
	// GIT_CONFIG_* 环境变量（authGitEnv），不进 argv（ps 可见面清零）。
	authEnv := r.authGitEnv(pr.Platform)
	prefix := []gitStep{
		{step: "add", argv: addArgs},
		{step: "commit", argv: []string{"-C", dir, "-c", "user.name=argus-bot",
			"-c", "user.email=" + FixCommitEmail, "commit", "-m", msg}},
	}
	directPush := gitStep{step: "push",
		// 全限定 refs/heads/*：工作副本 detached HEAD 时短目标名被 git 拒
		//（"destination ... not a full refname"，v8.8.5 43 实弹）。
		argv: []string{"-C", dir, "push", "origin", "HEAD:refs/heads/" + target},
		env:  authEnv}
	act := pushEffectAction(task.ID, pr.HeadSHA, mode, target, pr, tenant.FromContext(ctx))
	outcome, _, err := r.pushEffectRunner().DoPrepared(ctx, act,
		func(ctx context.Context) (any, error) {
			return prepareFixPush(r, ctx, task, pr, dir, mode, target)
		},
		func(ctx context.Context, prepared any, _ effect.Lease) (effect.Result, error) {
			steps := append([]gitStep{}, prefix...)
			if plan, ok := prepared.(fixPushPlan); ok && branchFormMode(mode) {
				steps = append(steps, gitStep{step: "push", argv: plan.argv, env: authEnv})
			} else {
				steps = append(steps, directPush)
			}
			if err := runFixGitPush(r, ctx, task, dir, steps, mode, pr.HeadSHA); err != nil {
				return effect.Result{}, err
			}
			return effect.Result{Payload: []byte(target)}, nil
		})
	if err != nil {
		if effect.RetryBlocked(err) {
			r.Log.Error("argus.runner.fix_push_effect_blocked", "task", task.ID, "mode", mode,
				"error", err.Error(), "hint", "副作用闸拒绝/结果未知：不重复推送（避免重复提交）")
			// 终态：pushing 不是终态，重试被闸挡住时必须显式落 skipped，
			// 否则任务看起来永远停在「正在推送」。
			r.setFixStatus(ctx, task, "push_skipped", "副作用闸拒绝/结果未知: "+err.Error())
			r.Audit.Log("fix.push", "task", task.ID, "mode", mode, "result", "skipped",
				"error", err.Error())
		}
		return "", false, false
	}
	return target, outcome == effect.OutcomeReplayed, true
}
