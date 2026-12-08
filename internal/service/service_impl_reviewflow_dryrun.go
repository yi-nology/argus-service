// service_impl_reviewflow_dryrun.go —— V13-b Workflow Dry Run：复用既有
// Task.DryRun 零副作用语义（分析照跑、结果照存，不回帖/不写 fix 分支）。
//
// 与 Bot Dry Run 的差异：工作流可能未绑定任何仓库，因此任务携带
// workflow_override artifact 显式指定已发布快照；runner 据此跳过绑定/互斥
// 检查，但 workflow when 条件仍生效（试跑要能验证条件路由）。
//
// 异步契约：返回 dry-run 任务 ID，客户端用既有 GET /tasks/:taskId 轮询。
package service

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	argus "github.com/yi-nology/argus/biz/model/argus"
	"github.com/yi-nology/argus/internal/bot"
	"github.com/yi-nology/argus/internal/domain"
	"github.com/yi-nology/argus/internal/plugin"
	"github.com/yi-nology/argus/internal/reviewflow"
	"github.com/yi-nology/argus/internal/storage"
)

func dryRunReviewWorkflow(s *Service, ctx context.Context, workflowID, platform, owner, repo, number string) (any, int) {
	if !canManage(ctx) {
		reviewWorkflowAdminDeny(s, ctx, "dry_run", workflowID)
		return apiErr("需要平台管理权（admin）"), http.StatusForbidden
	}
	platform, owner, repo, number = strings.TrimSpace(platform), strings.TrimSpace(owner),
		strings.TrimSpace(repo), strings.TrimSpace(number)
	if platform == "" || owner == "" || repo == "" || number == "" {
		return apiErr("platform/owner/repo/number 不能为空"), http.StatusBadRequest
	}
	wf, err := s.Store.GetReviewWorkflow(ctx, workflowID)
	if err != nil {
		return reviewWorkflowGetError(s, err)
	}
	if wf.Status != bot.StatusPublished || wf.CurrentVersion == 0 {
		return apiErr("工作流尚未发布，请先发布版本再试跑"), http.StatusConflict
	}
	snap, err := s.Store.GetReviewWorkflowVersion(ctx, wf.ID, wf.CurrentVersion)
	if err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			return apiErr("工作流当前版本快照不存在"), http.StatusConflict
		}
		s.log().Error("argus.reviewflow.dry_run_snapshot_failed", "workflow_id", wf.ID, "error", err.Error())
		return apiErr("读取工作流快照失败（内部错误）"), http.StatusInternalServerError
	}
	cfg, err := reviewflow.ParseConfig([]byte(snap.ConfigJSON))
	if err != nil {
		return apiErr("工作流配置非法：" + err.Error()), http.StatusConflict
	}
	cfg.Normalize()
	if err := cfg.Validate(); err != nil {
		return apiErr("工作流配置校验失败：" + err.Error()), http.StatusConflict
	}
	if status, msg := reviewWorkflowValidateBots(s, ctx, cfg); status != 0 {
		return apiErr(msg), status
	}
	kind := reviewWorkflowDryRunKind(s, ctx, cfg)
	override, err := json.Marshal(map[string]any{"workflow_id": wf.ID, "version": wf.CurrentVersion})
	if err != nil {
		return apiErr("构造 Workflow override 失败（内部错误）"), http.StatusInternalServerError
	}
	resp, status := s.CreateTaskDirect(ctx, kind, platform, owner, repo, number,
		map[string]string{plugin.ArtifactWorkflowOverride: string(override)}, true)
	if status != http.StatusOK {
		return apiErr(createTaskFailMsg(status)), status
	}
	// 同 PR 在飞任务幂等复用会返回既有任务（可能不是本次试跑、也不带 override）——
	// 不能把普通任务伪装成 dry-run 结果，明确 409 让调用方稍后重试。
	if resp.Duplicated != nil && *resp.Duplicated {
		return apiErr("该 PR 已有在飞任务（" + resp.Status + "），请等待完成后再试跑"), http.StatusConflict
	}
	if s.Audit != nil {
		s.audit(ctx, "reviewworkflow.dry_run", "workflow_id", wf.ID, "version", wf.CurrentVersion,
			"task_id", resp.TaskId, "repo", platform+":"+owner+"/"+repo, "number", number)
	}
	return &argus.DryRunReviewWorkflowResponse{
		TaskID: resp.TaskId, Status: resp.Status, DryRun: true,
	}, http.StatusOK
}

// reviewWorkflowDryRunKind 全部步骤都是 requirement 角色时建合规任务，否则代码审查。
// 混合角色按代码审查处理（工作流不改变单任务 kind 语义）。
func reviewWorkflowDryRunKind(s *Service, ctx context.Context, cfg reviewflow.Config) string {
	seen := make(map[string]bool, len(cfg.Steps))
	for i := range cfg.Steps {
		slug := cfg.Steps[i].Bot
		if seen[slug] {
			continue
		}
		seen[slug] = true
		rb, err := s.Store.GetReviewBotBySlug(ctx, slug)
		if err != nil || rb.Role != bot.RoleRequirement {
			return domain.TaskKindCodeReview
		}
	}
	return domain.TaskKindRequirementCompliance
}
