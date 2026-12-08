// service_impl_reviewflow_version.go —— 工作流发布/回滚/克隆/版本历史（V13-a）。
package service

import (
	"context"
	"errors"
	"net/http"
	"strings"

	argus "github.com/yi-nology/argus/biz/model/argus"
	"github.com/yi-nology/argus/internal/reviewflow"
	"github.com/yi-nology/argus/internal/storage"
)

const reviewWorkflowNoteMaxBytes = 255

func publishReviewWorkflow(s *Service, ctx context.Context, workflowID, note string) (any, int) {
	if !canManage(ctx) {
		reviewWorkflowAdminDeny(s, ctx, "publish", workflowID)
		return apiErr("需要平台管理权（admin）"), http.StatusForbidden
	}
	if strings.TrimSpace(workflowID) == "" {
		return apiErr("workflowId 不能为空"), http.StatusBadRequest
	}
	note = strings.TrimSpace(note)
	if len(note) > reviewWorkflowNoteMaxBytes {
		return apiErr("note 超过 255 字节"), http.StatusBadRequest
	}
	wf, err := s.Store.GetReviewWorkflow(ctx, workflowID)
	if err != nil {
		return reviewWorkflowGetError(s, err)
	}
	cfg, err := reviewWorkflowConfigFromStorage(wf)
	if err != nil {
		return apiErr("存储配置非法（内部错误）"), http.StatusInternalServerError
	}
	cfg.Normalize()
	if err := cfg.Validate(); err != nil {
		return apiErr("配置校验失败：" + err.Error()), http.StatusBadRequest
	}
	if status, msg := reviewWorkflowValidateBots(s, ctx, cfg); status != 0 {
		return apiErr(msg), status
	}
	cfgJSON, err := reviewWorkflowCanonicalJSON(cfg)
	if err != nil {
		return apiErr("配置校验失败：" + err.Error()), http.StatusBadRequest
	}
	actor := TokenFPFromContext(ctx)
	v, err := s.Store.PublishReviewWorkflowVersion(ctx, wf.ID, wf.CurrentVersion, cfgJSON, note, actor)
	if err != nil {
		if errors.Is(err, storage.ErrConflict) {
			return apiErr("版本已变化（并发发布），请刷新后重试"), http.StatusConflict
		}
		s.log().Error("argus.reviewflow.publish_failed", "workflow_id", wf.ID, "error", err.Error())
		return apiErr("发布工作流失败（内部错误）"), http.StatusInternalServerError
	}
	if s.Audit != nil {
		s.audit(ctx, "reviewworkflow.publish", "workflow_id", wf.ID,
			"from_version", wf.CurrentVersion, "to_version", v.Version, "steps", len(cfg.Steps))
	}
	fresh, err := s.Store.GetReviewWorkflow(ctx, wf.ID)
	if err != nil {
		return apiErr("发布成功但读取失败（内部错误）"), http.StatusInternalServerError
	}
	return &argus.PublishReviewWorkflowResponse{
		Workflow: toIDLReviewWorkflow(fresh),
		Version:  toIDLReviewWorkflowVersion(v),
	}, http.StatusOK
}

func rollbackReviewWorkflow(s *Service, ctx context.Context, workflowID string, version int, note string) (any, int) {
	if !canManage(ctx) {
		reviewWorkflowAdminDeny(s, ctx, "rollback", workflowID)
		return apiErr("需要平台管理权（admin）"), http.StatusForbidden
	}
	if strings.TrimSpace(workflowID) == "" {
		return apiErr("workflowId 不能为空"), http.StatusBadRequest
	}
	if version <= 0 {
		return apiErr("version 必须为正整数"), http.StatusBadRequest
	}
	note = strings.TrimSpace(note)
	if len(note) > reviewWorkflowNoteMaxBytes {
		return apiErr("note 超过 255 字节"), http.StatusBadRequest
	}
	wf, err := s.Store.GetReviewWorkflow(ctx, workflowID)
	if err != nil {
		return reviewWorkflowGetError(s, err)
	}
	snap, err := s.Store.GetReviewWorkflowVersion(ctx, wf.ID, version)
	if err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			return apiErr("目标版本不存在"), http.StatusNotFound
		}
		return apiErr("查询版本失败（内部错误）"), http.StatusInternalServerError
	}
	cfg, err := reviewflow.ParseConfig([]byte(snap.ConfigJSON))
	if err != nil {
		return apiErr("版本快照非法：" + err.Error()), http.StatusConflict
	}
	cfg.Normalize()
	if err := cfg.Validate(); err != nil {
		return apiErr("版本快照校验失败：" + err.Error()), http.StatusConflict
	}
	if status, msg := reviewWorkflowValidateBots(s, ctx, cfg); status != 0 {
		return apiErr("目标版本引用的 Bot 当前不可用：" + msg), status
	}
	actor := TokenFPFromContext(ctx)
	if err := s.Store.UpdateReviewWorkflow(ctx, wf.ID, reviewWorkflowUpdateFromConfig(cfg, true, actor)); err != nil {
		return apiErr("回写工作副本失败（内部错误）"), http.StatusInternalServerError
	}
	cfgJSON, err := reviewWorkflowCanonicalJSON(cfg)
	if err != nil {
		return apiErr("配置校验失败：" + err.Error()), http.StatusBadRequest
	}
	newV, err := s.Store.PublishReviewWorkflowVersion(ctx, wf.ID, wf.CurrentVersion, cfgJSON, note, actor)
	if err != nil {
		if errors.Is(err, storage.ErrConflict) {
			return apiErr("版本已变化（并发发布），请刷新后重试"), http.StatusConflict
		}
		s.log().Error("argus.reviewflow.rollback_publish_failed", "workflow_id", wf.ID, "error", err.Error())
		return apiErr("回滚发布失败（内部错误）"), http.StatusInternalServerError
	}
	if s.Audit != nil {
		s.audit(ctx, "reviewworkflow.rollback", "workflow_id", wf.ID,
			"target_version", version, "new_version", newV.Version)
	}
	fresh, err := s.Store.GetReviewWorkflow(ctx, wf.ID)
	if err != nil {
		return apiErr("回滚成功但读取失败（内部错误）"), http.StatusInternalServerError
	}
	return &argus.RollbackReviewWorkflowResponse{
		Workflow: toIDLReviewWorkflow(fresh),
		Version:  toIDLReviewWorkflowVersion(newV),
	}, http.StatusOK
}

func cloneReviewWorkflow(s *Service, ctx context.Context, workflowID, slug, name string) (any, int) {
	if !canManage(ctx) {
		reviewWorkflowAdminDeny(s, ctx, "clone", workflowID)
		return apiErr("需要平台管理权（admin）"), http.StatusForbidden
	}
	if strings.TrimSpace(slug) == "" {
		return apiErr("slug 不能为空"), http.StatusBadRequest
	}
	src, err := s.Store.GetReviewWorkflow(ctx, workflowID)
	if err != nil {
		return reviewWorkflowGetError(s, err)
	}
	cfg, err := reviewWorkflowConfigFromStorage(src)
	if err != nil {
		return apiErr("源配置非法（内部错误）"), http.StatusInternalServerError
	}
	cfg.Slug = strings.TrimSpace(slug)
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
		s.log().Error("argus.reviewflow.clone_failed", "error", err.Error())
		return apiErr("克隆工作流失败（内部错误）"), http.StatusInternalServerError
	}
	if s.Audit != nil {
		s.audit(ctx, "reviewworkflow.clone", "source_id", src.ID, "workflow_id", wf.ID, "slug", wf.Slug)
	}
	return &argus.CloneReviewWorkflowResponse{Workflow: toIDLReviewWorkflow(wf)}, http.StatusOK
}

func listReviewWorkflowVersions(s *Service, ctx context.Context, workflowID string, limit, offset int) (any, int) {
	if strings.TrimSpace(workflowID) == "" {
		return apiErr("workflowId 不能为空"), http.StatusBadRequest
	}
	rows, total, err := s.Store.ListReviewWorkflowVersions(ctx, workflowID, limit, offset)
	if err != nil {
		return apiErr("查询版本失败（内部错误）"), http.StatusInternalServerError
	}
	if total == 0 {
		if _, err := s.Store.GetReviewWorkflow(ctx, workflowID); err != nil {
			return reviewWorkflowGetError(s, err)
		}
	}
	out := &argus.ListReviewWorkflowVersionsResponse{
		Versions: make([]*argus.ReviewWorkflowVersion, 0, len(rows)),
		Total:    total,
	}
	for i := range rows {
		out.Versions = append(out.Versions, toIDLReviewWorkflowVersion(&rows[i]))
	}
	return out, http.StatusOK
}
