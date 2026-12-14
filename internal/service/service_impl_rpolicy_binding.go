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

// bindingsListAllCap 单策略绑定全量取回上限（P2-3④ 行过滤+内存分页的
// 有界兜底；仓级配置量级，1 万行远超现实）。
const bindingsListAllCap = 10000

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
	// P2-3④：admin 档之上的仓库维度——约束 token 不可绑约束外坐标
	// （repo-settings PUT 同款判定；矩阵 gate=repo）。
	if !s.Authorize(ctx, platform, owner, repo) {
		authzDeniedMetric(ctx, "/repo-policy-binding")
		return apiErr(ErrAuthzDenied.Error()), http.StatusForbidden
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
	// P2-3④：绑定读面此前免仓库维度——约束 token 可读约束外坐标的绑定
	// （跨仓元数据泄露）。越仓恒 403（不区分「无绑定」，无存在性侧信道）。
	if !s.Authorize(ctx, platform, owner, repo) {
		authzDeniedMetric(ctx, "/repo-policy-binding")
		return apiErr(ErrAuthzDenied.Error()), http.StatusForbidden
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
	// P2-3④ rows 门：约束 token 只可见约束内绑定。单策略绑定量有界
	// （仓级配置，非任务级大数据）——全量取回 → 行过滤 → 内存分页，
	// total=可见行数（先过滤后分页，页不因越权行出现空洞）。
	items, _, err := s.Store.ListReviewPolicyBindings(ctx, policyID, bindingsListAllCap, 0)
	if err != nil {
		s.log().Error("argus.rpolicy.bindings_failed", "error", err.Error())
		return apiErr("绑定列表读取失败（内部错误）"), http.StatusInternalServerError
	}
	filter := s.AuthorizeRowFilter(ctx)
	if filter != nil {
		authzDeniedMetric(ctx, "/repo-policy-bindings") // 行过滤发生（约束外绑定不可见）
	}
	visible := items[:0]
	for i := range items {
		b := items[i]
		if filter != nil && !filter(b.Platform, b.Owner, b.Repo) {
			continue
		}
		visible = append(visible, b)
	}
	if offset < 0 {
		offset = 0
	}
	if offset > len(visible) {
		offset = len(visible)
	}
	end := offset + limit
	if end > len(visible) {
		end = len(visible)
	}
	page := visible[offset:end]
	out := make([]*argus.ReviewPolicyBinding, 0, len(page))
	for i := range page {
		out = append(out, toIDLReviewPolicyBinding(&page[i]))
	}
	return &argus.ListReviewPolicyBindingsResponse{Items: out, Total: int64(len(visible))}, http.StatusOK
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
	// P2-3④：admin 档之上的仓库维度——约束 token 不可解约束外坐标
	// （与绑对称；矩阵 gate=repo）。
	if !s.Authorize(ctx, platform, owner, repo) {
		authzDeniedMetric(ctx, "/repo-policy-binding")
		return apiErr(ErrAuthzDenied.Error()), http.StatusForbidden
	}
	if err := s.Store.DeleteReviewPolicyBinding(ctx, platform, owner, repo); err != nil {
		s.log().Error("argus.rpolicy.unbind_failed", "error", err.Error())
		return apiErr("解绑失败（内部错误）"), http.StatusInternalServerError
	}
	s.audit(ctx, "reviewpolicy.unbind", "platform", platform, "owner", owner, "repo", repo)
	return &argus.DeleteReviewPolicyBindingResponse{Deleted: true}, http.StatusOK
}
