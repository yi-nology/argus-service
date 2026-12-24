// runner_impl_fixpush.go —— Runner 修复推送链（分支/CR/通知/状态）的包级实现。

package runner

import (
	"context"
	"errors"
	"fmt"

	"github.com/oagentkit/guardx/logredact"

	"github.com/yi-nology/argus/internal/domain"
	"github.com/yi-nology/argus/internal/effect"
	"github.com/yi-nology/argus/internal/obs"
	"github.com/yi-nology/argus/internal/plugin"
	"github.com/yi-nology/argus/internal/storage"
	"github.com/yi-nology/argus/internal/tenant"
	"github.com/yi-nology/go-git-platform/model"
	"github.com/yi-nology/go-git-platform/provider"
)

// fixResultFailed fix.cr 审计结果标签（word_tables distinct 域：与任务状态
// 同形不同义，另起名字）。
const fixResultFailed = "failed"

// branchFormMode 推送目标形态判定（单源）：branch 与 confirm 都推修复分支并
// 开 CR——confirm 是 branch 的用户面两阶段形态（验收 T4「正确 head → 推送成功
// （branch 形态开修复 PR）」），仅放行时机不同；direct 直推 PR 源分支。
func branchFormMode(mode string) bool { return mode == "branch" || mode == "confirm" }

// pushVerifiedFixes 的包级实现（转发壳见原文件）。
// pushVerifiedFixes 的包级实现（转发壳见原文件）。
// 阶段拆分防超长函数（原 141 行单体）：守卫 → 清场应用 → 副作用闸 → 收尾。
// 语义与拆分前逐字对齐（fixpush 测试钉住）。
func pushVerifiedFixes(r *Runner, ctx context.Context, task *storage.Task,
	pr *plugin.PRContext, dir string, findings []domain.Finding, verified int) {

	mode := r.Cfg.FixPushMode
	if mode == "" { // FixPush=true 但 mode 空（装配期手工置位）：按旧形态兜底
		mode = "direct"
	}
	// ① 取消/stale 守卫（Phase 3 spec §4「推送前检查取消标记」）
	if !pushPrecheck(r, ctx, task, mode) {
		return
	}
	r.setFixStatus(ctx, task, "pushing", "")
	// ② 清场 + Apply + 组合验证
	written, ok := pushCleanAndApply(r, ctx, task, dir, mode, pr.HeadSHA, findings)
	if !ok {
		return
	}
	if pr.HeadBranch == "" || len(written) == 0 {
		// #306：早退也必须落终态——pushing 不是终态（confirm 会误报「推送成功」，
		// 且再次 confirm 因状态非 await_confirm 被拒，无从重试）。
		reason := "no_files_written"
		if pr.HeadBranch == "" {
			reason = "head_branch_empty"
		}
		r.Log.Warn("argus.runner.fix_push_skipped", "task", task.ID, "mode", mode, "reason", reason)
		obs.IncrFixPush(ctx, mode, "skipped")
		r.setFixStatus(ctx, task, "push_skipped", reason)
		// Apply 已写入组合树：早退同样还原工作副本到 PR head（#307 不留污染）。
		restoreWorkcopyToHead(r, ctx, task, dir, pr.HeadSHA, "push_skipped")
		return
	}
	// ③ 步骤装配 + 副作用闸执行（至多一次；分支形态 CAS 计划在 Prepare）
	target, replayed, ok := pushViaEffect(r, ctx, task, pr, dir, mode, written, verified)
	// #307：推送后（无论成功失败）把工作副本还原到 PR head——修复提交与 Apply
	// 写入不得残留在同 key 复用的工作副本里（后续 Verify/证据读取/Apply 会看到污染树）。
	restoreWorkcopyToHead(r, ctx, task, dir, pr.HeadSHA, "post_push")
	if !ok {
		return
	}
	// ④ 状态/审计/开 PR 收尾
	r.Log.Info("argus.runner.fix_pushed", "task", task.ID, "mode", mode, "branch", target,
		"fixes", verified, "files", len(written), "replayed", replayed)
	if !replayed {
		obs.IncrFixPush(ctx, mode, "pushed")
	}
	if !branchFormMode(mode) { // branch/confirm 形态由 openFixPR 落 pr_created/cr_existed/pr_failed
		r.setFixStatus(ctx, task, "pushed", "")
	}
	// 审计留痕（v3.86.0）：bot 写远端分支是最高敏感动作，必须可追溯
	r.Audit.Log("fix.push", "task", task.ID, "mode", mode, "platform", pr.Platform,
		"owner", pr.Owner, "repo", pr.Repo, "number", pr.Number, "branch", target,
		"fixes", verified, "files", len(written), "replayed", replayed)
	if branchFormMode(mode) {
		r.openFixPR(ctx, task, pr, target, verified)
	}
}

// gitStep 修复链 git 步骤（#66）：step 是显式失败分类标签（add/commit/push），
// 指标/状态不再从 argv 下标猜（附带凭证的 argv[2] 会取到 "-c"，分类失真）；
// 凭证经 env（git 官方 GIT_CONFIG_* 协议）注入，绝不进 argv（ps 可见面清零）。
type gitStep struct {
	step string   // "add" | "commit" | "push"——失败分类/指标标签
	argv []string // git 参数（不含可执行名；凭证禁止出现在这里）
	env  []string // 附加 KEY=VALUE 环境（authGitEnv 产物；nil = 无附加）
}

// runFixGitPush 执行 add/commit/push 步骤；失败时按显式 step 分类落状态并清场。
func runFixGitPush(r *Runner, ctx context.Context, task *storage.Task, dir string,
	steps []gitStep, mode, headSHA string) error {
	for _, s := range steps {
		code, stderr, ok := r.gitRunEnv(ctx, dir, s.argv, s.env)
		if !ok {
			failed := s.step + "_failed"
			r.Log.Warn("argus.runner.fix_push_failed", "task", task.ID, "step", s.step,
				"code", code, "stderr", logredact.Redact(stderr))
			obs.IncrFixPush(ctx, mode, failed)
			r.setFixStatus(ctx, task, "push_failed", failed)
			// push/commit 失败：清场收尾到 PR head——裸 reset --hard 会停在已
			// 创建的 fix 提交上，同 key 复用的工作副本被污染（#307）。
			restoreWorkcopyToHead(r, ctx, task, dir, headSHA, "git_push_failed")
			return fmt.Errorf("修复推送失败: %s", failed)
		}
	}
	return nil
}

// restoreWorkcopyToHead 把工作副本 HEAD 与树还原到指定 PR head（headSHA 空时
// 退回裸 reset --hard，兼容无 head 绑定的存量场景）。#307：同 worktreeKey 复用
// 的工作副本必须以 PR head 为基准清场，修复提交/Apply 写入不得残留。
func restoreWorkcopyToHead(r *Runner, ctx context.Context, task *storage.Task,
	dir, headSHA, step string) {
	reset := []string{"-C", dir, "reset", "--hard"}
	if headSHA != "" {
		reset = append(reset, headSHA)
	}
	if code, stderr, ok := r.gitRun(ctx, dir, reset); !ok {
		r.Log.Warn("argus.runner.fix_reset_failed", "task", task.ID, "step", step,
			"code", code, "stderr", logredact.Redact(stderr))
	}
	if code, stderr, ok := r.gitRun(ctx, dir, []string{"-C", dir, "clean", "-fd"}); !ok {
		r.Log.Warn("argus.runner.fix_clean_failed", "task", task.ID, "step", step,
			"code", code, "stderr", logredact.Redact(stderr))
	}
}

// findOpenFixCR 的包级实现（转发壳见原文件）。
func findOpenFixCR(r *Runner, ctx context.Context, pr *plugin.PRContext,
	branch string) *model.ChangeRequest {
	crs, _, err := r.SDK.ListCRs(ctx, pr.Platform, provider.ListCROptions{
		Owner: pr.Owner, Repo: pr.Repo,
		// 不按 TargetBranch 过滤：修复 CR 目标可能是回落的原 MR target
		// （被审源分支已删时 resolveFixCRTarget 回落），按 HeadBranch 过滤
		// 会漏掉自己上一轮开的 CR → 收敛失效重复开。
		SourceBranch: branch,
		State:        model.CRStateOpened,
	})
	if err != nil {
		r.Log.Warn("argus.runner.fix_cr_dedup_query_failed", "task", pr.Number,
			"error", err.Error())
		return nil
	}
	for _, cr := range crs {
		if cr != nil && cr.SourceBranch == branch {
			return cr
		}
	}
	return nil
}

// notifyFixPRUpdated 的包级实现（转发壳见原文件）。
func notifyFixPRUpdated(r *Runner, ctx context.Context, task *storage.Task,
	pr *plugin.PRContext, cr *model.ChangeRequest, verified int) {
	if r.SDK == nil {
		return
	}
	link := cr.WebURL
	if link == "" && cr.Number != "" {
		link = fmt.Sprintf("%s/%s/pull/%s", pr.Owner, pr.Repo, cr.Number)
	}
	body := fmt.Sprintf("🔧 修复已更新至 #%s（%d 条沙箱验证通过，Task `%s`）：\n\n"+
		"%s\n\n同目标 PR 复用本修复 PR（按 PR 收敛，不新开）；合并即进入本分支，"+
		"回滚=关闭该 PR。<!-- argus:fix_cr task_id=%s pr=%s -->",
		cr.Number, verified, task.ID, link, task.ID, pr.Number)
	if _, err := r.SDK.CreateIssueComment(ctx, pr.Platform, pr.Owner, pr.Repo, pr.Number, body); err != nil {
		r.Log.Warn("argus.runner.fix_notify_failed", "task", task.ID, "error", err.Error())
		return
	}
}

// openFixPR 的包级实现（转发壳见原文件）。
func openFixPR(r *Runner, ctx context.Context, task *storage.Task,
	pr *plugin.PRContext, branch string, verified int) {
	if r.SDK == nil {
		r.Log.Warn("argus.runner.fix_pr_skipped", "task", task.ID, "reason", "sdk 未装配")
		obs.IncrFixPush(ctx, "branch", "cr_failed")
		return
	}
	// 按 PR 收敛查重（Phase 3 spec §4）：同目标 PR 已有 open 修复 PR（同源分支）
	// → 不新开，回帖更新（分支已被本轮 push 刷新）——「同一 PR 多次审查不产生
	// 多个待处理修复 PR」验收。查重失败按无既有处理（宁可多开也不吞主链路）。
	if existing := r.findOpenFixCR(ctx, pr, branch); existing != nil {
		r.Log.Info("argus.runner.fix_cr_converged", "task", task.ID, "branch", branch,
			"cr", existing.Number)
		obs.IncrFixPush(ctx, "branch", "cr_existed")
		r.Audit.Log("fix.cr", "task", task.ID, "result", "existed", "platform", pr.Platform,
			"owner", pr.Owner, "repo", pr.Repo, "branch", branch, "cr", existing.Number)
		r.notifyFixPRUpdated(ctx, task, pr, existing, verified)
		r.setFixStatus(ctx, task, "cr_existed", "")
		return
	}
	title := fmt.Sprintf("fix(argus): %d 条沙箱验证通过的审查修复", verified)
	desc := fmt.Sprintf("由 argus 修复验证环自动生成。\n\n"+
		"- 来源任务: %s（PR %s/%s#%s）\n"+
		"- 修复分支 `%s`，每条修改已在隔离沙箱逐条验证，组合补丁已通过整体构建验证（%d 条）\n"+
		"- 合并本 PR 即把修复带进原审查分支；回滚=关闭本 PR 并删除修复分支\n"+
		"- 审计: fix.push(mode=branch) / fix.cr 留痕可追溯",
		task.ID, pr.Owner, pr.Repo, pr.Number, branch, verified)
	crOpts := provider.CreateCROptions{
		Owner:              pr.Owner,
		Repo:               pr.Repo,
		Title:              title,
		Description:        desc,
		SourceBranch:       branch,
		TargetBranch:       pr.HeadBranch,
		RemoveSourceBranch: true,                           // 合并即清理修复分支（回滚面只剩关 PR）
		Draft:              r.Cfg != nil && r.Cfg.FixDraft, // ggp#160 红利（v0.138）
	}
	// C1 副作用闸：修复 PR 创建至多一次。Replayed 时恢复既有 CR 身份继续通知/
	// 状态回写，不重复开 PR。#63：取消复查放 Prepare（未施加任何副作用即放弃，
	// 不落未知态）；目标分支同放 Prepare（resolveFixCRTarget——被审源分支已删
	// 时回落原 MR target，否则 CreateCR 400 会把闸标 unknown）。
	act := crEffectAction(task.ID, pr.HeadSHA, branch, pr, tenant.FromContext(ctx))
	outcome, res, err := r.crEffectRunner().DoPrepared(ctx, act,
		func(ctx context.Context) (any, error) {
			if cerr := fixCRCancelled(r, ctx, task); cerr != nil {
				return nil, cerr
			}
			return resolveFixCRTarget(r, ctx, pr), nil
		},
		func(ctx context.Context, prepared any, _ effect.Lease) (effect.Result, error) {
			opts := crOpts
			if t, ok := prepared.(string); ok && t != "" {
				opts.TargetBranch = t
			}
			cr, err := r.SDK.CreateCR(ctx, pr.Platform, opts)
			// 平台创建面无 Draft 参数（ggp#160 台账：gitlab/gitea/forgejo/tencentcode）→
			// ErrDraftNotSupported 降级非 Draft 重试——能力诚实：有就用没有回落。
			if err != nil && errors.Is(err, provider.ErrDraftNotSupported) {
				r.Log.Warn("argus.runner.fix_draft_unsupported", "task", task.ID,
					"platform", pr.Platform, "hint", "平台不支持 Draft，降级非 Draft 重试")
				opts.Draft = false
				cr, err = r.SDK.CreateCR(ctx, pr.Platform, opts)
			}
			if err != nil {
				return effect.Result{}, err
			}
			return encodeCRResult(cr), nil
		})
	if err != nil {
		// #63 闸内取消：状态已由 fixCRCancelled 落 pr_skipped，不得再被下面的
		// pr_failed 分支覆写。
		if errors.Is(err, errFixAborted) {
			return
		}
		if effect.RetryBlocked(err) {
			r.Log.Warn("argus.runner.fix_cr_skipped", "task", task.ID, "branch", branch,
				"error", err.Error(), "hint", "副作用闸拒绝/结果未知：不重复创建修复 PR")
			// 终态：不把「被闸挡住」留在 pushing（会被误读成仍在执行）。
			r.setFixStatus(ctx, task, "pr_skipped", "副作用闸拒绝/结果未知: "+err.Error())
			r.Audit.Log("fix.cr", "task", task.ID, "result", "skipped", "platform", pr.Platform,
				"owner", pr.Owner, "repo", pr.Repo, "branch", branch, "error", err.Error())
			return
		}
		r.Log.Warn("argus.runner.fix_cr_failed", "task", task.ID, "branch", branch,
			"error", err.Error())
		obs.IncrFixPush(ctx, "branch", "cr_failed")
		r.setFixStatus(ctx, task, "pr_failed", err.Error())
		r.Audit.Log("fix.cr", "task", task.ID, "result", fixResultFailed, "platform", pr.Platform,
			"owner", pr.Owner, "repo", pr.Repo, "branch", branch, "error", err.Error())
		return
	}
	cr, derr := decodeCRResult(res)
	if derr != nil {
		r.Log.Warn("argus.runner.fix_cr_result_invalid", "task", task.ID, "error", derr.Error())
		r.setFixStatus(ctx, task, "pr_failed", derr.Error())
		r.Audit.Log("fix.cr", "task", task.ID, "result", fixResultFailed, "platform", pr.Platform,
			"owner", pr.Owner, "repo", pr.Repo, "branch", branch, "error", derr.Error())
		return
	}
	replayed := outcome == effect.OutcomeReplayed
	if !replayed {
		obs.IncrFixPush(ctx, "branch", "cr_created")
	}
	r.setFixStatus(ctx, task, "pr_created", "")
	r.Audit.Log("fix.cr", "task", task.ID, "result", "created", "platform", pr.Platform,
		"owner", pr.Owner, "repo", pr.Repo, "branch", branch, "cr", cr.Number,
		"url", cr.WebURL, "replayed", replayed)
	r.Log.Info("argus.runner.fix_cr_created", "task", task.ID, "branch", branch,
		"cr", cr.Number, "url", cr.WebURL, "replayed", replayed)
	// 重放表示该 Key 的修复 PR 已完成创建——通知评论在首次施加时已发过，
	// 再发会形成重复评论；审计/指标仍保留重放事实。
	if !replayed {
		r.notifyFixPR(ctx, task, pr, cr)
	}
}

// notifyFixPR 的包级实现（转发壳见原文件）。
func notifyFixPR(r *Runner, ctx context.Context, task *storage.Task,
	pr *plugin.PRContext, cr *model.ChangeRequest) {
	if r.SDK == nil {
		return
	}
	link := cr.WebURL
	if link == "" && cr.Number != "" {
		link = fmt.Sprintf("%s/%s/pull/%s", pr.Owner, pr.Repo, cr.Number) // 无 URL 时退化为号链
	}
	body := fmt.Sprintf("🔧 已生成修复 PR #%s：%s\n\n"+
		"每条修改均已在隔离沙箱通过编译验证（Task `%s`）；合并即进入本分支，"+
		"回滚=关闭该 PR。<!-- argus:fix_cr task_id=%s pr=%s -->",
		cr.Number, link, task.ID, task.ID, pr.Number)
	if _, err := r.SDK.CreateIssueComment(ctx, pr.Platform, pr.Owner, pr.Repo, pr.Number, body); err != nil {
		r.Log.Warn("argus.runner.fix_notify_failed", "task", task.ID, "error", err.Error())
		r.Audit.Log("fix.cr", "task", task.ID, "result", "notify_failed",
			"platform", pr.Platform, "owner", pr.Owner, "repo", pr.Repo, "error", err.Error())
		return
	}
	r.Audit.Log("fix.cr", "task", task.ID, "result", "notified", "platform", pr.Platform,
		"owner", pr.Owner, "repo", pr.Repo, "number", pr.Number, "cr", cr.Number)
}

// setFixStatus 的包级实现（转发壳见原文件）。
func setFixStatus(r *Runner, ctx context.Context, task *storage.Task, status, detail string) {
	if r.Store == nil { // 打桩场景（openFixPR 单测无 Store）：内存态照回写
		task.FixStatus = status
		return
	}
	if err := r.Store.UpdateTaskFixStatus(ctx, task.ID, status); err != nil {
		r.Log.Warn("argus.runner.fix_status_write_failed", "task", task.ID,
			"status", status, "error", err.Error())
		return
	}
	task.FixStatus = status
	if detail != "" {
		r.Audit.Log("fix.status", "task", task.ID, "status", status, "detail", detail)
	}
}
