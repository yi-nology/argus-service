// service_impl_reviewflow.go —— Review Workflow CRUD/导出/导入/模板（V13-a）。
package service

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	argus "github.com/yi-nology/argus/biz/model/argus"
	"github.com/yi-nology/argus/internal/reviewflow"
	"github.com/yi-nology/argus/internal/storage"
)

func createReviewWorkflow(s *Service, ctx context.Context, body []byte) (any, int) {
	if !canManage(ctx) {
		reviewWorkflowAdminDeny(s, ctx, "create", "")
		return apiErr("需要平台管理权（admin）"), http.StatusForbidden
	}
	cfg, err := reviewWorkflowParseConfig(body)
	if err != nil {
		return apiErr(err.Error()), http.StatusBadRequest
	}
	if status, msg := reviewWorkflowValidateBots(s, ctx, cfg); status != 0 {
		return apiErr(msg), status
	}
	wf := reviewWorkflowStorageFromConfig(cfg, TokenFPFromContext(ctx))
	if err := s.Store.CreateReviewWorkflow(ctx, wf); err != nil {
		if errors.Is(err, storage.ErrConflict) {
			return apiErr("slug 已被占用（同租户 Workflow 或已删除 Workflow 的历史保留）"), http.StatusConflict
		}
		s.log().Error("argus.reviewflow.create_failed", "error", err.Error())
		return apiErr("创建工作流失败（内部错误）"), http.StatusInternalServerError
	}
	if s.Audit != nil {
		s.audit(ctx, "reviewworkflow.create", "workflow_id", wf.ID, "slug", wf.Slug, "steps", len(cfg.Steps))
	}
	return &argus.CreateReviewWorkflowResponse{Workflow: toIDLReviewWorkflow(wf)}, http.StatusOK
}

func updateReviewWorkflow(s *Service, ctx context.Context, workflowID string, body []byte) (any, int) {
	if !canManage(ctx) {
		reviewWorkflowAdminDeny(s, ctx, "update", workflowID)
		return apiErr("需要平台管理权（admin）"), http.StatusForbidden
	}
	if strings.TrimSpace(workflowID) == "" {
		return apiErr("workflowId 不能为空"), http.StatusBadRequest
	}
	wf, err := s.Store.GetReviewWorkflow(ctx, workflowID)
	if err != nil {
		return reviewWorkflowGetError(s, err)
	}
	cfg, err := reviewWorkflowParseConfig(body)
	if err != nil {
		return apiErr(err.Error()), http.StatusBadRequest
	}
	if cfg.Slug != wf.Slug {
		return apiErr("slug 不可修改（如需新标识请克隆后使用新 slug）"), http.StatusBadRequest
	}
	if status, msg := reviewWorkflowValidateBots(s, ctx, cfg); status != 0 {
		return apiErr(msg), status
	}
	dirty := false
	if wf.CurrentVersion > 0 {
		latest, verr := s.Store.GetReviewWorkflowVersion(ctx, wf.ID, wf.CurrentVersion)
		if verr == nil {
			canonical, cerr := reviewWorkflowCanonicalJSON(cfg)
			if cerr != nil {
				return apiErr(cerr.Error()), http.StatusBadRequest
			}
			dirty = canonical != latest.ConfigJSON
		} else if !errors.Is(verr, storage.ErrNotFound) {
			s.log().Error("argus.reviewflow.version_read_failed", "workflow_id", wf.ID, "error", verr.Error())
			return apiErr("读取当前版本失败（内部错误）"), http.StatusInternalServerError
		} else {
			dirty = true
		}
	}
	if err := s.Store.UpdateReviewWorkflow(ctx, wf.ID, reviewWorkflowUpdateFromConfig(cfg, dirty, TokenFPFromContext(ctx))); err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			return apiErr("工作流不存在"), http.StatusNotFound
		}
		s.log().Error("argus.reviewflow.update_failed", "workflow_id", wf.ID, "error", err.Error())
		return apiErr("更新工作流失败（内部错误）"), http.StatusInternalServerError
	}
	if s.Audit != nil {
		s.audit(ctx, "reviewworkflow.update", "workflow_id", wf.ID, "slug", cfg.Slug, "dirty", dirty)
	}
	fresh, err := s.Store.GetReviewWorkflow(ctx, wf.ID)
	if err != nil {
		return apiErr("更新成功但读取失败（内部错误）"), http.StatusInternalServerError
	}
	return &argus.UpdateReviewWorkflowResponse{Workflow: toIDLReviewWorkflow(fresh)}, http.StatusOK
}

func getReviewWorkflow(s *Service, ctx context.Context, workflowID string) (any, int) {
	if strings.TrimSpace(workflowID) == "" {
		return apiErr("workflowId 不能为空"), http.StatusBadRequest
	}
	wf, err := s.Store.GetReviewWorkflow(ctx, workflowID)
	if err != nil {
		return reviewWorkflowGetError(s, err)
	}
	return &argus.GetReviewWorkflowResponse{Workflow: toIDLReviewWorkflow(wf)}, http.StatusOK
}

func listReviewWorkflows(s *Service, ctx context.Context, status, query string, limit, offset int) (any, int) {
	rows, total, err := s.Store.ListReviewWorkflows(ctx, storage.ListReviewWorkflowsFilter{
		Status: strings.TrimSpace(status),
		Query:  strings.TrimSpace(query),
		Limit:  limit,
		Offset: offset,
	})
	if err != nil {
		s.log().Error("argus.reviewflow.list_failed", "error", err.Error())
		return apiErr("查询工作流列表失败（内部错误）"), http.StatusInternalServerError
	}
	out := &argus.ListReviewWorkflowsResponse{
		Workflows: make([]*argus.ReviewWorkflow, 0, len(rows)),
		Total:     total,
	}
	for i := range rows {
		out.Workflows = append(out.Workflows, toIDLReviewWorkflow(&rows[i]))
	}
	return out, http.StatusOK
}

func deleteReviewWorkflow(s *Service, ctx context.Context, workflowID string) (any, int) {
	if !canManage(ctx) {
		reviewWorkflowAdminDeny(s, ctx, "delete", workflowID)
		return apiErr("需要平台管理权（admin）"), http.StatusForbidden
	}
	if strings.TrimSpace(workflowID) == "" {
		return apiErr("workflowId 不能为空"), http.StatusBadRequest
	}
	if err := s.Store.SoftDeleteReviewWorkflow(ctx, workflowID); err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			return apiErr("工作流不存在"), http.StatusNotFound
		}
		s.log().Error("argus.reviewflow.delete_failed", "workflow_id", workflowID, "error", err.Error())
		return apiErr("删除工作流失败（内部错误）"), http.StatusInternalServerError
	}
	if s.Audit != nil {
		s.audit(ctx, "reviewworkflow.delete", "workflow_id", workflowID)
	}
	return &argus.DeleteReviewWorkflowResponse{Deleted: true}, http.StatusOK
}

func exportReviewWorkflow(s *Service, ctx context.Context, workflowID string) (any, int) {
	wf, err := s.Store.GetReviewWorkflow(ctx, workflowID)
	if err != nil {
		return reviewWorkflowGetError(s, err)
	}
	cfg, err := reviewWorkflowConfigFromStorage(wf)
	if err != nil {
		return apiErr("存储配置非法（内部错误）"), http.StatusInternalServerError
	}
	cfgJSON, err := reviewWorkflowCanonicalJSON(cfg)
	if err != nil {
		return apiErr("配置校验失败：" + err.Error()), http.StatusConflict
	}
	return &argus.ExportReviewWorkflowResponse{
		ConfigJSON:     cfgJSON,
		CurrentVersion: int32(wf.CurrentVersion),
		ExportedAt:     i64Ptr(time.Now().Unix()),
	}, http.StatusOK
}

func importReviewWorkflow(s *Service, ctx context.Context, body []byte, slug, name string) (any, int) {
	if !canManage(ctx) {
		reviewWorkflowAdminDeny(s, ctx, "import", "")
		return apiErr("需要平台管理权（admin）"), http.StatusForbidden
	}
	cfg, err := reviewWorkflowParseConfig(body)
	if err != nil {
		return apiErr(err.Error()), http.StatusBadRequest
	}
	if strings.TrimSpace(slug) != "" {
		cfg.Slug = strings.TrimSpace(slug)
	}
	if strings.TrimSpace(name) != "" {
		cfg.Name = strings.TrimSpace(name)
	}
	cfg.Normalize()
	if err := cfg.Validate(); err != nil {
		return apiErr(err.Error()), http.StatusBadRequest
	}
	if status, msg := reviewWorkflowValidateBots(s, ctx, cfg); status != 0 {
		return apiErr(msg), status
	}
	wf := reviewWorkflowStorageFromConfig(cfg, TokenFPFromContext(ctx))
	if err := s.Store.CreateReviewWorkflow(ctx, wf); err != nil {
		if errors.Is(err, storage.ErrConflict) {
			return apiErr("slug 已被占用（同租户 Workflow 或已删除 Workflow 的历史保留）"), http.StatusConflict
		}
		s.log().Error("argus.reviewflow.import_failed", "error", err.Error())
		return apiErr("导入工作流失败（内部错误）"), http.StatusInternalServerError
	}
	if s.Audit != nil {
		s.audit(ctx, "reviewworkflow.import", "workflow_id", wf.ID, "slug", wf.Slug)
	}
	return &argus.ImportReviewWorkflowResponse{Workflow: toIDLReviewWorkflow(wf)}, http.StatusOK
}

func listReviewWorkflowTemplates(_ *Service, _ context.Context) (any, int) {
	src := reviewflow.Templates()
	out := &argus.ListReviewWorkflowTemplatesResponse{
		Templates: make([]*argus.ReviewWorkflowTemplate, 0, len(src)),
	}
	for i := range src {
		cfgJSON, err := reviewWorkflowCanonicalJSON(src[i].Config)
		if err != nil {
			continue // 内置模板自身非法是编程错误；跳过避免拖垮整个列表
		}
		out.Templates = append(out.Templates, &argus.ReviewWorkflowTemplate{
			Slug:        src[i].Slug,
			Name:        src[i].Name,
			Description: src[i].Description,
			ConfigJSON:  cfgJSON,
		})
	}
	return out, http.StatusOK
}

func reviewWorkflowGetError(s *Service, err error) (any, int) {
	if errors.Is(err, storage.ErrNotFound) {
		return apiErr("工作流不存在"), http.StatusNotFound
	}
	s.log().Error("argus.reviewflow.get_failed", "error", err.Error())
	return apiErr("查询工作流失败（内部错误）"), http.StatusInternalServerError
}

func reviewWorkflowAdminDeny(s *Service, ctx context.Context, action, subject string) {
	authzDeniedMetric(ctx, "reviewworkflow."+action)
	s.log().Warn("argus.reviewflow.denied", "action", action, "subject", subject,
		"token_fp", TokenFPFromContext(ctx))
}
