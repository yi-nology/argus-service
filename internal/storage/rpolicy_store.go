// rpolicy_store.go —— ReviewPolicy 存储门面（#16 后半批次 1b）：类型/常量/
// Store 一行转发壳。实现见 store_impl_rpolicy.go（策略）与
// store_impl_rpolicy_binding.go（绑定）。

package storage

import (
	"context"
)

// 状态词表（与 rpolicy 包常量同域；存储层只存字符串）。
const (
	rpolicyStatusDraft     = "draft"
	rpolicyStatusPublished = "published"
	rpolicyStatusDisabled  = "disabled"
)

// ListReviewPoliciesFilter 列表过滤（status/搜索 slug+name）。
type ListReviewPoliciesFilter struct {
	Status string
	Search string
	Limit  int
	Offset int
}

// ReviewPolicyUpdate 工作副本字段更新（nil=不改）。
type ReviewPolicyUpdate struct {
	Name          *string
	Description   *string
	ConfigJSON    *string
	SchemaVersion *string
	Dirty         *bool
	UpdatedBy     string
}

// CreateReviewPolicy 新建策略草稿。
func (s *Store) CreateReviewPolicy(ctx context.Context, p *ReviewPolicy) error {
	return createReviewPolicy(s, ctx, p)
}

// GetReviewPolicy 按 ID 取（软删排除）。
func (s *Store) GetReviewPolicy(ctx context.Context, id string) (*ReviewPolicy, error) {
	return getReviewPolicy(s, ctx, id)
}

// GetReviewPolicyBySlug 按 slug 取（软删排除）。
func (s *Store) GetReviewPolicyBySlug(ctx context.Context, slug string) (*ReviewPolicy, error) {
	return getReviewPolicyBySlug(s, ctx, slug)
}

// ListReviewPolicies 列表（含总数）。
func (s *Store) ListReviewPolicies(ctx context.Context, f ListReviewPoliciesFilter) ([]ReviewPolicy, int64, error) {
	return listReviewPolicies(s, ctx, f)
}

// UpdateReviewPolicy 更新工作副本。
func (s *Store) UpdateReviewPolicy(ctx context.Context, id string, u ReviewPolicyUpdate) error {
	return updateReviewPolicy(s, ctx, id, u)
}

// SoftDeleteReviewPolicy 软删。
func (s *Store) SoftDeleteReviewPolicy(ctx context.Context, id string) error {
	return softDeleteReviewPolicy(s, ctx, id)
}

// PublishReviewPolicyVersion 发布新版本（CAS）。
func (s *Store) PublishReviewPolicyVersion(ctx context.Context, policyID string,
	expectedCurrent int, configJSON, note, createdBy string) (*ReviewPolicyVersion, error) {
	return publishReviewPolicyVersion(s, ctx, policyID, expectedCurrent, configJSON, note, createdBy)
}

// ListReviewPolicyVersions 版本历史。
func (s *Store) ListReviewPolicyVersions(ctx context.Context, policyID string, limit, offset int) ([]ReviewPolicyVersion, int64, error) {
	return listReviewPolicyVersions(s, ctx, policyID, limit, offset)
}

// GetReviewPolicyVersion 取指定版本（version<=0 = current）。
func (s *Store) GetReviewPolicyVersion(ctx context.Context, policyID string, version int) (*ReviewPolicyVersion, error) {
	return getReviewPolicyVersion(s, ctx, policyID, version)
}

// ReviewPolicyBindingUpsert 绑定入参（坐标 → policy）。
type ReviewPolicyBindingUpsert struct {
	TenantID  string
	PolicyID  string
	Platform  string
	Owner     string
	Repo      string
	CreatedBy string
}

// UpsertReviewPolicyBinding 绑定仓库坐标（同坐标覆盖换 policy）。
func (s *Store) UpsertReviewPolicyBinding(ctx context.Context, u ReviewPolicyBindingUpsert) error {
	return upsertReviewPolicyBinding(s, ctx, u)
}

// DeleteReviewPolicyBinding 解绑仓库坐标（幂等）。
func (s *Store) DeleteReviewPolicyBinding(ctx context.Context, platform, owner, repo string) error {
	return deleteReviewPolicyBinding(s, ctx, platform, owner, repo)
}

// GetReviewPolicyBinding 查坐标绑定（无绑定 nil, nil）。
func (s *Store) GetReviewPolicyBinding(ctx context.Context, platform, owner, repo string) (*ReviewPolicyBinding, error) {
	return getReviewPolicyBinding(s, ctx, platform, owner, repo)
}

// ListReviewPolicyBindings 按 policy 列绑定。
func (s *Store) ListReviewPolicyBindings(ctx context.Context, policyID string, limit, offset int) ([]ReviewPolicyBinding, int64, error) {
	return listReviewPolicyBindings(s, ctx, policyID, limit, offset)
}
