// service_reviewflow.go —— Review Workflow 注册面（V13-a）门面：HTTP handler
// 只看到 (any, int) 双值；实现拆在 service_impl_reviewflow*.go 与
// service_reviewflow_dto.go。
//
// 权限：写 admin（service 内 canManage + requiredScope 路由档），读 read。
// 信任锚点：步骤引用的 Bot 必须同租户已发布，且其 harness 生效启用；工作流
// 只做确定性组合，不引入新的执行体/凭证面。
package service

import (
	"context"
)

// CreateReviewWorkflow 创建草稿（POST /workflows；body 为 schema v1 JSON）。
func (s *Service) CreateReviewWorkflow(ctx context.Context, body []byte) (any, int) {
	return createReviewWorkflow(s, ctx, body)
}

// UpdateReviewWorkflow 更新工作副本（PUT /workflows/:workflowId）。
func (s *Service) UpdateReviewWorkflow(ctx context.Context, workflowID string, body []byte) (any, int) {
	return updateReviewWorkflow(s, ctx, workflowID, body)
}

// GetReviewWorkflow 工作流详情（GET /workflows/:workflowId）。
func (s *Service) GetReviewWorkflow(ctx context.Context, workflowID string) (any, int) {
	return getReviewWorkflow(s, ctx, workflowID)
}

// ListReviewWorkflows 工作流列表（GET /workflows）。
func (s *Service) ListReviewWorkflows(ctx context.Context, status, query string, limit, offset int) (any, int) {
	return listReviewWorkflows(s, ctx, status, query, limit, offset)
}

// DeleteReviewWorkflow 软删除（DELETE /workflows/:workflowId）。
func (s *Service) DeleteReviewWorkflow(ctx context.Context, workflowID string) (any, int) {
	return deleteReviewWorkflow(s, ctx, workflowID)
}

// PublishReviewWorkflow 发布新版本（POST /workflows/:workflowId/publish）。
func (s *Service) PublishReviewWorkflow(ctx context.Context, workflowID, note string) (any, int) {
	return publishReviewWorkflow(s, ctx, workflowID, note)
}

// RollbackReviewWorkflow 回滚到指定版本并发布（POST /workflows/:workflowId/rollback）。
func (s *Service) RollbackReviewWorkflow(ctx context.Context, workflowID string, version int, note string) (any, int) {
	return rollbackReviewWorkflow(s, ctx, workflowID, version, note)
}

// CloneReviewWorkflow 克隆为新草稿（POST /workflows/:workflowId/clone）。
func (s *Service) CloneReviewWorkflow(ctx context.Context, workflowID, slug, name string) (any, int) {
	return cloneReviewWorkflow(s, ctx, workflowID, slug, name)
}

// ExportReviewWorkflow 导出 schema v1 JSON（GET /workflows/:workflowId/export）。
func (s *Service) ExportReviewWorkflow(ctx context.Context, workflowID string) (any, int) {
	return exportReviewWorkflow(s, ctx, workflowID)
}

// ImportReviewWorkflow 导入 schema v1 JSON（POST /workflows/import）。
func (s *Service) ImportReviewWorkflow(ctx context.Context, body []byte, slug, name string) (any, int) {
	return importReviewWorkflow(s, ctx, body, slug, name)
}

// ListReviewWorkflowTemplates 内置模板（GET /workflow-templates）。
func (s *Service) ListReviewWorkflowTemplates(ctx context.Context) (any, int) {
	return listReviewWorkflowTemplates(s, ctx)
}

// ListReviewWorkflowVersions 版本历史（GET /workflows/:workflowId/versions）。
func (s *Service) ListReviewWorkflowVersions(ctx context.Context, workflowID string, limit, offset int) (any, int) {
	return listReviewWorkflowVersions(s, ctx, workflowID, limit, offset)
}

// BindReviewWorkflow 绑定到仓库（POST /workflows/:workflowId/bind）。
func (s *Service) BindReviewWorkflow(ctx context.Context, workflowID, platform, owner, repo string, priority int) (any, int) {
	return bindReviewWorkflow(s, ctx, workflowID, platform, owner, repo, priority)
}

// UnbindReviewWorkflow 解除绑定（DELETE /workflows/:workflowId/bind）。
func (s *Service) UnbindReviewWorkflow(ctx context.Context, workflowID, platform, owner, repo string) (any, int) {
	return unbindReviewWorkflow(s, ctx, workflowID, platform, owner, repo)
}

// ListReviewWorkflowBindings 绑定列表（GET /workflows/:workflowId/bindings）。
func (s *Service) ListReviewWorkflowBindings(ctx context.Context, workflowID string) (any, int) {
	return listReviewWorkflowBindings(s, ctx, workflowID)
}

// DryRunReviewWorkflow 试跑工作流（POST /workflows/:workflowId/dry-run）：
// 建 dry-run 任务；运行时用 workflow_override 显式指定快照，零外部副作用。
func (s *Service) DryRunReviewWorkflow(ctx context.Context, workflowID, platform, owner, repo, number string) (any, int) {
	return dryRunReviewWorkflow(s, ctx, workflowID, platform, owner, repo, number)
}
