// store_reviewflow.go —— ReviewWorkflow 持久化门面（V13-a）：转发壳，
// 实现在 store_impl_reviewflow.go（max_methods_per_type 纪律）。
package storage

import "context"

// ReviewWorkflowUpdate 工作副本整字段替换（service 读-改-写；零值也写入）。
type ReviewWorkflowUpdate struct {
	Name          string
	Description   string
	SchemaVersion string
	ConfigJSON    string
	Dirty         bool
	UpdatedBy     string
}

// ListReviewWorkflowsFilter 列表过滤（空字段 = 不过滤）。
type ListReviewWorkflowsFilter struct {
	Status string
	Query  string
	Limit  int
	Offset int
}

// CreateReviewWorkflow 创建草稿；同租户 slug 冲突返回 ErrConflict。
func (s *Store) CreateReviewWorkflow(ctx context.Context, wf *ReviewWorkflow) error {
	return createReviewWorkflow(s, ctx, wf)
}

// GetReviewWorkflow 按 ID 取（软删除不可见）。
func (s *Store) GetReviewWorkflow(ctx context.Context, id string) (*ReviewWorkflow, error) {
	return getReviewWorkflow(s, ctx, id)
}

// GetReviewWorkflowBySlug 按 slug 取（同租户唯一）。
func (s *Store) GetReviewWorkflowBySlug(ctx context.Context, slug string) (*ReviewWorkflow, error) {
	return getReviewWorkflowBySlug(s, ctx, slug)
}

// ListReviewWorkflows 列表（过滤 + 分页）。
func (s *Store) ListReviewWorkflows(ctx context.Context, f ListReviewWorkflowsFilter) ([]ReviewWorkflow, int64, error) {
	return listReviewWorkflows(s, ctx, f)
}

// UpdateReviewWorkflow 整字段替换工作副本。
func (s *Store) UpdateReviewWorkflow(ctx context.Context, id string, u ReviewWorkflowUpdate) error {
	return updateReviewWorkflow(s, ctx, id, u)
}

// SoftDeleteReviewWorkflow 软删除并级联停用绑定。
func (s *Store) SoftDeleteReviewWorkflow(ctx context.Context, id string) error {
	return softDeleteReviewWorkflow(s, ctx, id)
}

// PublishReviewWorkflowVersion 发布新版本（expectedCurrent CAS）。
func (s *Store) PublishReviewWorkflowVersion(ctx context.Context, workflowID string, expectedCurrent int,
	configJSON, note, createdBy string) (*ReviewWorkflowVersion, error) {
	return publishReviewWorkflowVersion(s, ctx, workflowID, expectedCurrent, configJSON, note, createdBy, nil)
}

// PublishReviewWorkflowVersionWithCopy 发布新版本 + 同事务同步工作副本
// （P2-3③ 同款回滚原子性：config_json 与派生列随快照/指针同事务落库）。
func (s *Store) PublishReviewWorkflowVersionWithCopy(ctx context.Context, workflowID string, expectedCurrent int,
	configJSON, note, createdBy string, copy *ReviewWorkflowUpdate) (*ReviewWorkflowVersion, error) {
	return publishReviewWorkflowVersion(s, ctx, workflowID, expectedCurrent, configJSON, note, createdBy, copy)
}

// ListReviewWorkflowVersions 版本历史（新→旧）。
func (s *Store) ListReviewWorkflowVersions(ctx context.Context, workflowID string, limit, offset int) ([]ReviewWorkflowVersion, int64, error) {
	return listReviewWorkflowVersions(s, ctx, workflowID, limit, offset)
}

// GetReviewWorkflowVersion 指定版本快照。
func (s *Store) GetReviewWorkflowVersion(ctx context.Context, workflowID string, version int) (*ReviewWorkflowVersion, error) {
	return getReviewWorkflowVersion(s, ctx, workflowID, version)
}

// UpsertReviewWorkflowBinding 绑定工作流到仓库（同坐标幂等）。
func (s *Store) UpsertReviewWorkflowBinding(ctx context.Context, b *ReviewWorkflowBinding) error {
	return upsertReviewWorkflowBinding(s, ctx, b)
}

// DeleteReviewWorkflowBinding 解除绑定。
func (s *Store) DeleteReviewWorkflowBinding(ctx context.Context, workflowID, platform, owner, repo string) error {
	return deleteReviewWorkflowBinding(s, ctx, workflowID, platform, owner, repo)
}

// ListReviewWorkflowBindings 某工作流的全部绑定。
func (s *Store) ListReviewWorkflowBindings(ctx context.Context, workflowID string) ([]ReviewWorkflowBinding, error) {
	return listReviewWorkflowBindings(s, ctx, workflowID)
}

// ListReviewWorkflowBindingsForRepo 某仓库的全部工作流绑定（runner 消费）。
func (s *Store) ListReviewWorkflowBindingsForRepo(ctx context.Context, platform, owner, repo string) ([]ReviewWorkflowBinding, error) {
	return listReviewWorkflowBindingsForRepo(s, ctx, platform, owner, repo)
}
