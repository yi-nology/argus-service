// service_rpolicy.go —— ReviewPolicyService 导出方法（HTTP handler 入口）
// 与 IDL 投影转换（#16 后半 / V13.4 批次 2）。包级实现见
// service_impl_rpolicy.go。
package service

import (
	"context"

	argus "github.com/yi-nology/argus/biz/model/argus"
	"github.com/yi-nology/argus/internal/storage"
)

// CreateReviewPolicy 创建草稿（POST /review-policies）。
func (s *Service) CreateReviewPolicy(ctx context.Context, body []byte) (any, int) {
	return createReviewPolicySvc(s, ctx, body)
}

// UpdateReviewPolicy 更新工作副本（PUT /review-policies/:policyId）。
func (s *Service) UpdateReviewPolicy(ctx context.Context, policyID string, body []byte) (any, int) {
	return updateReviewPolicySvc(s, ctx, policyID, body)
}

// GetReviewPolicy 详情（GET /review-policies/:policyId）。
func (s *Service) GetReviewPolicy(ctx context.Context, policyID string) (any, int) {
	return getReviewPolicySvc(s, ctx, policyID)
}

// ListReviewPolicies 列表（GET /review-policies）。
func (s *Service) ListReviewPolicies(ctx context.Context, req *argus.ListReviewPoliciesRequest) (any, int) {
	return listReviewPoliciesSvc(s, ctx, req)
}

// DeleteReviewPolicy 软删除（DELETE /review-policies/:policyId）。
func (s *Service) DeleteReviewPolicy(ctx context.Context, policyID string) (any, int) {
	return deleteReviewPolicySvc(s, ctx, policyID)
}

// PublishReviewPolicy 发布新版本（POST /review-policies/:policyId/publish）。
func (s *Service) PublishReviewPolicy(ctx context.Context, policyID, note string) (any, int) {
	return publishReviewPolicySvc(s, ctx, policyID, note)
}

// RollbackReviewPolicy 回滚到指定版本并发布（POST /review-policies/:policyId/rollback）。
func (s *Service) RollbackReviewPolicy(ctx context.Context, policyID string, version int, note string) (any, int) {
	return rollbackReviewPolicySvc(s, ctx, policyID, version, note)
}

// ListReviewPolicyVersions 版本历史（GET /review-policies/:policyId/versions）。
func (s *Service) ListReviewPolicyVersions(ctx context.Context, policyID string, limit, offset int) (any, int) {
	return listReviewPolicyVersionsSvc(s, ctx, policyID, limit, offset)
}

// UpsertReviewPolicyBinding 绑定仓库坐标（PUT /repo-policy-binding）。
func (s *Service) UpsertReviewPolicyBinding(ctx context.Context, req *argus.UpsertReviewPolicyBindingRequest) (any, int) {
	return upsertReviewPolicyBindingSvc(s, ctx, req)
}

// GetReviewPolicyBinding 查坐标绑定（GET /repo-policy-binding）。
func (s *Service) GetReviewPolicyBinding(ctx context.Context, platform, owner, repo string) (any, int) {
	return getReviewPolicyBindingSvc(s, ctx, platform, owner, repo)
}

// DeleteReviewPolicyBinding 解绑仓库坐标（DELETE /repo-policy-binding）。
func (s *Service) DeleteReviewPolicyBinding(ctx context.Context, platform, owner, repo string) (any, int) {
	return deleteReviewPolicyBindingSvc(s, ctx, platform, owner, repo)
}

// ListReviewPolicyBindings 按 policy 列绑定（GET /repo-policy-bindings）。
func (s *Service) ListReviewPolicyBindings(ctx context.Context, policyID string, limit, offset int) (any, int) {
	return listReviewPolicyBindingsSvc(s, ctx, policyID, limit, offset)
}

// toIDLReviewPolicy policy 行 → IDL 投影。
func toIDLReviewPolicy(p *storage.ReviewPolicy) *argus.ReviewPolicy {
	out := &argus.ReviewPolicy{
		ID:             p.ID,
		Slug:           p.Slug,
		Name:           p.Name,
		Status:         p.Status,
		SchemaVersion:  p.SchemaVersion,
		CurrentVersion: int32(p.CurrentVersion),
		Dirty:          p.Dirty,
		CreatedBy:      strPtr(p.CreatedBy),
		UpdatedBy:      strPtr(p.UpdatedBy),
	}
	if p.Description != "" {
		out.Description = strPtr(p.Description)
	}
	if p.ConfigJSON != "" {
		out.ConfigJSON = strPtr(p.ConfigJSON)
	}
	if !p.CreatedAt.IsZero() {
		out.CreatedAt = i64Ptr(p.CreatedAt.Unix())
	}
	if !p.UpdatedAt.IsZero() {
		out.UpdatedAt = i64Ptr(p.UpdatedAt.Unix())
	}
	return out
}

// toIDLReviewPolicyVersion 版本行 → IDL 投影。
func toIDLReviewPolicyVersion(v *storage.ReviewPolicyVersion) *argus.ReviewPolicyVersion {
	out := &argus.ReviewPolicyVersion{
		ID:         v.ID,
		PolicyID:   v.PolicyID,
		Version:    int32(v.Version),
		ConfigJSON: strPtr(v.ConfigJSON),
		CreatedBy:  strPtr(v.CreatedBy),
	}
	if v.Note != "" {
		out.Note = strPtr(v.Note)
	}
	if !v.CreatedAt.IsZero() {
		out.CreatedAt = i64Ptr(v.CreatedAt.Unix())
	}
	return out
}

// toIDLReviewPolicyBinding 绑定行 → IDL 投影。
func toIDLReviewPolicyBinding(b *storage.ReviewPolicyBinding) *argus.ReviewPolicyBinding {
	out := &argus.ReviewPolicyBinding{
		ID:        b.ID,
		PolicyID:  b.PolicyID,
		Platform:  b.Platform,
		Owner:     b.Owner,
		Repo:      b.Repo,
		CreatedBy: strPtr(b.CreatedBy),
	}
	if !b.CreatedAt.IsZero() {
		out.CreatedAt = i64Ptr(b.CreatedAt.Unix())
	}
	return out
}
