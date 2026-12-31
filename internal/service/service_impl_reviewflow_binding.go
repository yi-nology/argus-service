// service_impl_reviewflow_binding.go —— Review Workflow ↔ 仓库绑定（V13-b）。
//
// 互斥纪律：同仓最多 1 个 workflow 绑定；workflow 绑定与 Bot 绑定互斥
// （fail-closed，避免两套选择面静默覆盖）。
package service

import (
	"context"
	"errors"
	"net/http"
	"strings"

	argus "github.com/yi-nology/argus/biz/model/argus"
	"github.com/yi-nology/argus/internal/bot"
	"github.com/yi-nology/argus/internal/storage"
)

func bindReviewWorkflow(s *Service, ctx context.Context, workflowID, platform, owner, repo string, priority int) (any, int) {
	if !canManage(ctx) {
		reviewWorkflowAdminDeny(s, ctx, "bind", workflowID)
		return apiErr("需要平台管理权（admin）"), http.StatusForbidden
	}
	platform, owner, repo = strings.TrimSpace(platform), strings.TrimSpace(owner), strings.TrimSpace(repo)
	if platform == "" || owner == "" || repo == "" {
		return apiErr("platform/owner/repo 不能为空"), http.StatusBadRequest
	}
	if strings.ContainsAny(platform+owner+repo, " \t\r\n") || strings.Contains(owner, "/") || strings.Contains(repo, "/") {
		return apiErr("platform/owner/repo 含非法字符"), http.StatusBadRequest
	}
	if !s.Authorize(ctx, platform, owner, repo) {
		authzDeniedMetric(ctx, "/workflows/bindings")
		return apiErr(ErrAuthzDenied.Error()), http.StatusForbidden
	}
	wf, err := s.Store.GetReviewWorkflow(ctx, workflowID)
	if err != nil {
		return reviewWorkflowGetError(s, err)
	}
	if wf.Status != bot.StatusPublished || wf.CurrentVersion == 0 {
		return apiErr("工作流尚未发布，请先发布版本再绑定"), http.StatusConflict
	}
	// 与 Bot 绑定互斥：已绑 Bot 的仓库不允许再绑工作流。
	if bots, err := s.Store.ListReviewBotBindingsForRepo(ctx, platform, owner, repo); err != nil {
		return apiErr("查询 Bot 绑定失败（内部错误）"), http.StatusInternalServerError
	} else if len(bots) > 0 {
		return apiErr("该仓库已绑定 Bot，工作流与 Bot 绑定互斥（请先解绑 Bot）"), http.StatusConflict
	}
	// 同仓最多一个工作流绑定（幂等重绑同 workflow 除外）。
	if rows, err := s.Store.ListReviewWorkflowBindingsForRepo(ctx, platform, owner, repo); err != nil {
		return apiErr("查询工作流绑定失败（内部错误）"), http.StatusInternalServerError
	} else {
		for i := range rows {
			if rows[i].WorkflowID != wf.ID {
				return apiErr("该仓库已绑定其他工作流（同仓最多 1 个）"), http.StatusConflict
			}
		}
	}
	binding := &storage.ReviewWorkflowBinding{
		WorkflowID: wf.ID,
		Platform:   platform,
		Owner:      owner,
		Repo:       repo,
		Enabled:    true,
		Priority:   priority,
		CreatedBy:  TokenFPFromContext(ctx),
	}
	if err := s.Store.UpsertReviewWorkflowBinding(ctx, binding); err != nil {
		s.log().Error("argus.reviewflow.bind_failed", "workflow_id", wf.ID, "error", err.Error())
		return apiErr("绑定工作流失败（内部错误）"), http.StatusInternalServerError
	}
	if s.Audit != nil {
		s.audit(ctx, "reviewworkflow.bind", "workflow_id", wf.ID,
			"repo", platform+":"+owner+"/"+repo, "priority", priority)
	}
	return &argus.BindReviewWorkflowResponse{Binding: toIDLReviewWorkflowBinding(binding)}, http.StatusOK
}

func unbindReviewWorkflow(s *Service, ctx context.Context, workflowID, platform, owner, repo string) (any, int) {
	if !canManage(ctx) {
		reviewWorkflowAdminDeny(s, ctx, "unbind", workflowID)
		return apiErr("需要平台管理权（admin）"), http.StatusForbidden
	}
	platform, owner, repo = strings.TrimSpace(platform), strings.TrimSpace(owner), strings.TrimSpace(repo)
	if platform == "" || owner == "" || repo == "" {
		return apiErr("platform/owner/repo 不能为空"), http.StatusBadRequest
	}
	if !s.Authorize(ctx, platform, owner, repo) {
		authzDeniedMetric(ctx, "/workflows/bindings")
		return apiErr(ErrAuthzDenied.Error()), http.StatusForbidden
	}
	if err := s.Store.DeleteReviewWorkflowBinding(ctx, workflowID, platform, owner, repo); err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			return apiErr("绑定不存在"), http.StatusNotFound
		}
		s.log().Error("argus.reviewflow.unbind_failed", "workflow_id", workflowID, "error", err.Error())
		return apiErr("解除绑定失败（内部错误）"), http.StatusInternalServerError
	}
	if s.Audit != nil {
		s.audit(ctx, "reviewworkflow.unbind", "workflow_id", workflowID, "repo", platform+":"+owner+"/"+repo)
	}
	return &argus.DeleteReviewWorkflowBindingResponse{Deleted: true}, http.StatusOK
}

func listReviewWorkflowBindings(s *Service, ctx context.Context, workflowID string) (any, int) {
	if strings.TrimSpace(workflowID) == "" {
		return apiErr("workflowId 不能为空"), http.StatusBadRequest
	}
	if _, err := s.Store.GetReviewWorkflow(ctx, workflowID); err != nil {
		return reviewWorkflowGetError(s, err)
	}
	rows, err := s.Store.ListReviewWorkflowBindings(ctx, workflowID)
	if err != nil {
		return apiErr("查询绑定失败（内部错误）"), http.StatusInternalServerError
	}
	filter := s.AuthorizeRowFilter(ctx)
	if filter != nil {
		authzDeniedMetric(ctx, "/workflows/bindings")
	}
	out := &argus.ListReviewWorkflowBindingsResponse{
		Bindings: make([]*argus.ReviewWorkflowBinding, 0, len(rows)),
	}
	for i := range rows {
		if filter != nil && !filter(rows[i].Platform, rows[i].Owner, rows[i].Repo) {
			continue
		}
		out.Bindings = append(out.Bindings, toIDLReviewWorkflowBinding(&rows[i]))
	}
	return out, http.StatusOK
}
