// service_impl_rpolicy_binding.go —— ReviewPolicy 服务层实现·绑定面（#16 后半
// 批次 2）。信任锚：绑定时校验 policy 同租户**已发布**（current_version≥1 且
// status=published）——未发布的策略不能作为仓库基线（fail-closed）。
package service

import (
	"context"
	"errors"
	"net/http"
	"strings"

	argus "github.com/yi-nology/argus/biz/model/argus"
	"github.com/yi-nology/argus/internal/rpolicy"
	"github.com/yi-nology/argus/internal/storage"
)

// rpolicyAnchorPublished 信任锚：policy 必须存在且已发布。
func rpolicyAnchorPublished(s *Service, ctx context.Context, policyID string) (*storage.ReviewPolicy, int) {
	p, err := s.Store.GetReviewPolicy(ctx, policyID)
	if err != nil {
		if errors.Is(err, storage.ErrReviewPolicyNotFound) {
			return nil, http.StatusNotFound
		}
		return nil, http.StatusInternalServerError
	}
	if p.Status != rpolicy.StatusPublished || p.CurrentVersion < 1 {
		return nil, http.StatusConflict // 未发布策略不可作为仓库基线
	}
	return p, 0
}

func upsertReviewPolicyBindingSvc(s *Service, ctx context.Context, req *argus.UpsertReviewPolicyBindingRequest) (any, int) {
	if !canManage(ctx) {
		rpolicyAdminDeny(s, ctx, "bind", req.GetPolicyID())
		return apiErr("需要平台管理权（admin）"), http.StatusForbidden
	}
	platform := strings.TrimSpace(req.GetPlatform())
	owner := strings.TrimSpace(req.GetOwner())
	repo := strings.TrimSpace(req.GetRepo())
	policyID := strings.TrimSpace(req.GetPolicyID())
	if platform == "" || owner == "" || repo == "" || policyID == "" {
		return apiErr("platform/owner/repo/policy_id 均不能为空"), http.StatusBadRequest
	}
	if _, code := rpolicyAnchorPublished(s, ctx, policyID); code != 0 {
		if code == http.StatusNotFound {
			return apiErr("策略不存在或已删除"), http.StatusNotFound
		}
		return apiErr("策略未发布（先发布再绑定）"), http.StatusConflict
	}
	u := storage.ReviewPolicyBindingUpsert{
		PolicyID:  policyID,
		Platform:  platform,
		Owner:     owner,
		Repo:      repo,
		CreatedBy: TokenFPFromContext(ctx),
	}
	if err := s.Store.UpsertReviewPolicyBinding(ctx, u); err != nil {
		if errors.Is(err, storage.ErrReviewPolicyNotFound) {
			// 事务锚（P2-3）：预检通过后、落库前策略被并发删除
			return apiErr("策略不存在或已删除"), http.StatusNotFound
		}
		s.log().Error("argus.rpolicy.bind_failed", "error", err.Error())
		return apiErr("绑定失败（内部错误）"), http.StatusInternalServerError
	}
	s.audit(ctx, "reviewpolicy.bind", "policy_id", policyID,
		"platform", platform, "owner", owner, "repo", repo)
	b, err := s.Store.GetReviewPolicyBinding(ctx, platform, owner, repo)
	if err != nil || b == nil {
		return apiErr("绑定成功但回读失败（内部错误）"), http.StatusInternalServerError
	}
	return &argus.UpsertReviewPolicyBindingResponse{Binding: toIDLReviewPolicyBinding(b)}, http.StatusOK
}

func getReviewPolicyBindingSvc(s *Service, ctx context.Context, platform, owner, repo string) (any, int) {
	if strings.TrimSpace(platform) == "" || strings.TrimSpace(owner) == "" || strings.TrimSpace(repo) == "" {
		return apiErr("platform/owner/repo 均不能为空"), http.StatusBadRequest
	}
	b, err := s.Store.GetReviewPolicyBinding(ctx, platform, owner, repo)
	if err != nil {
		s.log().Error("argus.rpolicy.binding_get_failed", "error", err.Error())
		return apiErr("读取绑定失败（内部错误）"), http.StatusInternalServerError
	}
	if b == nil {
		return &argus.GetReviewPolicyBindingResponse{}, http.StatusOK // 无绑定 = 空投影
	}
	return &argus.GetReviewPolicyBindingResponse{Binding: toIDLReviewPolicyBinding(b)}, http.StatusOK
}

func listReviewPolicyBindingsSvc(s *Service, ctx context.Context, policyID string, limit, offset int) (any, int) {
	if strings.TrimSpace(policyID) == "" {
		return apiErr("policy_id 不能为空"), http.StatusBadRequest
	}
	if limit <= 0 {
		limit = 50
	}
	items, total, err := s.Store.ListReviewPolicyBindings(ctx, policyID, limit, offset)
	if err != nil {
		s.log().Error("argus.rpolicy.bindings_failed", "error", err.Error())
		return apiErr("绑定列表读取失败（内部错误）"), http.StatusInternalServerError
	}
	out := make([]*argus.ReviewPolicyBinding, 0, len(items))
	for i := range items {
		out = append(out, toIDLReviewPolicyBinding(&items[i]))
	}
	return &argus.ListReviewPolicyBindingsResponse{Items: out, Total: total}, http.StatusOK
}

func deleteReviewPolicyBindingSvc(s *Service, ctx context.Context, platform, owner, repo string) (any, int) {
	if !canManage(ctx) {
		rpolicyAdminDeny(s, ctx, "unbind", platform+"/"+owner+"/"+repo)
		return apiErr("需要平台管理权（admin）"), http.StatusForbidden
	}
	platform = strings.TrimSpace(platform)
	owner = strings.TrimSpace(owner)
	repo = strings.TrimSpace(repo)
	if platform == "" || owner == "" || repo == "" {
		return apiErr("platform/owner/repo 均不能为空"), http.StatusBadRequest
	}
	if err := s.Store.DeleteReviewPolicyBinding(ctx, platform, owner, repo); err != nil {
		s.log().Error("argus.rpolicy.unbind_failed", "error", err.Error())
		return apiErr("解绑失败（内部错误）"), http.StatusInternalServerError
	}
	s.audit(ctx, "reviewpolicy.unbind", "platform", platform, "owner", owner, "repo", repo)
	return &argus.DeleteReviewPolicyBindingResponse{Deleted: true}, http.StatusOK
}
