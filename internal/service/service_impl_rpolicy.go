// service_impl_rpolicy.go —— ReviewPolicy 服务层实现·策略面（#16 后半批次 2）。
// 信任锚：绑定时校验 policy 已发布（绑定面见 service_impl_rpolicy_binding.go）；
// 审计词表 reviewpolicy.*；RBAC 读 read / 写 admin（canManage 门）。
package service

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"

	argus "github.com/yi-nology/argus/biz/model/argus"
	"github.com/yi-nology/argus/internal/rpolicy"
	"github.com/yi-nology/argus/internal/storage"
)

// rpolicyGetErr 存储读错误 → HTTP（404/500）。
func rpolicyGetErr(err error) (any, int) {
	if errors.Is(err, storage.ErrReviewPolicyNotFound) {
		return apiErr("审查策略不存在或已删除"), http.StatusNotFound
	}
	return apiErr("读取审查策略失败（内部错误）"), http.StatusInternalServerError
}

// rpolicyAdminDeny 审计 admin 拒绝（读面无拒——读走 requiredScope）。
func rpolicyAdminDeny(s *Service, ctx context.Context, action, policyID string) {
	s.audit(ctx, "reviewpolicy.denied", "action", action, "policy_id", policyID)
}

func createReviewPolicySvc(s *Service, ctx context.Context, body []byte) (any, int) {
	if !canManage(ctx) {
		rpolicyAdminDeny(s, ctx, "create", "")
		return apiErr("需要平台管理权（admin）"), http.StatusForbidden
	}
	cfg, err := rpolicy.ParseConfig(body)
	if err != nil {
		return apiErr(err.Error()), http.StatusBadRequest
	}
	cfg.Normalize()
	actor := TokenFPFromContext(ctx)
	p := &storage.ReviewPolicy{
		// TenantID 不显式设：DB default 'default' 生效，租户 scope 走
		// tenant.WithScope ctx 机制（hprofile 同款）。
		ID:            storage.NewReviewPolicyID(),
		Slug:          cfg.Slug,
		Name:          cfg.Name,
		Description:   cfg.Description,
		Status:        rpolicy.StatusDraft,
		SchemaVersion: cfg.SchemaVersion,
		CreatedBy:     actor,
		UpdatedBy:     actor,
	}
	if cj, jerr := cfg.ToJSON(); jerr == nil {
		p.ConfigJSON = string(cj)
	}
	if err := s.Store.CreateReviewPolicy(ctx, p); err != nil {
		if errors.Is(err, storage.ErrConflict) {
			return apiErr("slug 已被占用（同租户策略或已删除策略的历史保留）"), http.StatusConflict
		}
		s.log().Error("argus.rpolicy.create_failed", "error", err.Error())
		return apiErr("创建审查策略失败（内部错误）"), http.StatusInternalServerError
	}
	s.audit(ctx, "reviewpolicy.create", "policy_id", p.ID, "slug", p.Slug)
	return &argus.CreateReviewPolicyResponse{Policy: toIDLReviewPolicy(p)}, http.StatusOK
}

func updateReviewPolicySvc(s *Service, ctx context.Context, policyID string, body []byte) (any, int) {
	if !canManage(ctx) {
		rpolicyAdminDeny(s, ctx, "update", policyID)
		return apiErr("需要平台管理权（admin）"), http.StatusForbidden
	}
	if strings.TrimSpace(policyID) == "" {
		return apiErr("policyId 不能为空"), http.StatusBadRequest
	}
	if _, err := s.Store.GetReviewPolicy(ctx, policyID); err != nil {
		return rpolicyGetErr(err)
	}
	cfg, err := rpolicy.ParseConfig(body)
	if err != nil {
		return apiErr(err.Error()), http.StatusBadRequest
	}
	cfg.Normalize()
	cj, jerr := cfg.ToJSON()
	if jerr != nil {
		return apiErr("配置序列化失败（内部错误）"), http.StatusInternalServerError
	}
	u := storage.ReviewPolicyUpdate{
		Name:          &cfg.Name,
		Description:   &cfg.Description,
		ConfigJSON:    strPtr(string(cj)),
		SchemaVersion: &cfg.SchemaVersion,
		UpdatedBy:     TokenFPFromContext(ctx),
	}
	if err := s.Store.UpdateReviewPolicy(ctx, policyID, u); err != nil {
		if errors.Is(err, storage.ErrReviewPolicyNotFound) {
			return rpolicyGetErr(err)
		}
		s.log().Error("argus.rpolicy.update_failed", "error", err.Error())
		return apiErr("更新审查策略失败（内部错误）"), http.StatusInternalServerError
	}
	s.audit(ctx, "reviewpolicy.update", "policy_id", policyID, "slug", cfg.Slug)
	p, err := s.Store.GetReviewPolicy(ctx, policyID)
	if err != nil {
		return rpolicyGetErr(err)
	}
	return &argus.UpdateReviewPolicyResponse{Policy: toIDLReviewPolicy(p)}, http.StatusOK
}

func getReviewPolicySvc(s *Service, ctx context.Context, policyID string) (any, int) {
	p, err := s.Store.GetReviewPolicy(ctx, policyID)
	if err != nil {
		return rpolicyGetErr(err)
	}
	return &argus.GetReviewPolicyResponse{Policy: toIDLReviewPolicy(p)}, http.StatusOK
}

func listReviewPoliciesSvc(s *Service, ctx context.Context, req *argus.ListReviewPoliciesRequest) (any, int) {
	f := storage.ListReviewPoliciesFilter{Limit: 50, Status: req.GetStatus(), Search: req.GetQuery()}
	if l := int(req.GetLimit()); l > 0 {
		f.Limit = l
	}
	if o := int(req.GetOffset()); o > 0 {
		f.Offset = o
	}
	items, total, err := s.Store.ListReviewPolicies(ctx, f)
	if err != nil {
		s.log().Error("argus.rpolicy.list_failed", "error", err.Error())
		return apiErr("列表失败（内部错误）"), http.StatusInternalServerError
	}
	out := make([]*argus.ReviewPolicy, 0, len(items))
	for i := range items {
		out = append(out, toIDLReviewPolicy(&items[i]))
	}
	return &argus.ListReviewPoliciesResponse{Items: out, Total: total}, http.StatusOK
}

func deleteReviewPolicySvc(s *Service, ctx context.Context, policyID string) (any, int) {
	if !canManage(ctx) {
		rpolicyAdminDeny(s, ctx, "delete", policyID)
		return apiErr("需要平台管理权（admin）"), http.StatusForbidden
	}
	if strings.TrimSpace(policyID) == "" {
		return apiErr("policyId 不能为空"), http.StatusBadRequest
	}
	// 绑定拒删：有绑定先解绑（与 Bot/workflow 级联停用语义对齐——此处显式
	// 拒绝并要求先解绑，避免静默断链）。查询失败 fail-closed：不能因查询
	// 抖动绕过唯一防线留下悬空绑定。
	_, btotal, berr := s.Store.ListReviewPolicyBindings(ctx, policyID, 1, 0)
	if berr != nil {
		s.log().Error("argus.rpolicy.bind_check_failed", "policy_id", policyID, "error", berr.Error())
		return apiErr("绑定清单查询失败（拒绝删除）"), http.StatusInternalServerError
	}
	if btotal > 0 {
		return apiErr("审查策略仍被仓库绑定（先解绑再删除）"), http.StatusConflict
	}
	if err := s.Store.SoftDeleteReviewPolicy(ctx, policyID); err != nil {
		if errors.Is(err, storage.ErrReviewPolicyNotFound) {
			return rpolicyGetErr(err)
		}
		if errors.Is(err, storage.ErrConflict) {
			// 事务锚（P2-3）：预检通过后、落库前新绑定并发落库——拒删防悬空
			return apiErr("审查策略仍被仓库绑定（先解绑再删除）"), http.StatusConflict
		}
		s.log().Error("argus.rpolicy.delete_failed", "error", err.Error())
		return apiErr("删除失败（内部错误）"), http.StatusInternalServerError
	}
	s.audit(ctx, "reviewpolicy.delete", "policy_id", policyID)
	return &argus.DeleteReviewPolicyResponse{Deleted: true}, http.StatusOK
}

// rpolicyNoteMaxBytes 版本备注上限（与列 VARCHAR(255) 对齐；hprofile/
// reviewbot/reviewflow 同款入口校验——超长在 MySQL 严格模式是 1406→500）。
const rpolicyNoteMaxBytes = 255

func publishReviewPolicySvc(s *Service, ctx context.Context, policyID, note string) (any, int) {
	if len(note) > rpolicyNoteMaxBytes {
		return apiErr("note 超过 255 字节上限"), http.StatusBadRequest
	}
	if !canManage(ctx) {
		rpolicyAdminDeny(s, ctx, "publish", policyID)
		return apiErr("需要平台管理权（admin）"), http.StatusForbidden
	}
	p, err := s.Store.GetReviewPolicy(ctx, policyID)
	if err != nil {
		return rpolicyGetErr(err)
	}
	cfgJSON := p.ConfigJSON
	if strings.TrimSpace(cfgJSON) == "" {
		return apiErr("策略配置为空（先更新再发布）"), http.StatusBadRequest
	}
	// 发布前严格复校验（fail-closed：脏配置不得发布）。
	if _, perr := rpolicy.ParseConfig([]byte(cfgJSON)); perr != nil {
		return apiErr("策略配置校验失败（拒绝发布）: " + perr.Error()), http.StatusBadRequest
	}
	v, err := s.Store.PublishReviewPolicyVersion(ctx, policyID, p.CurrentVersion,
		cfgJSON, note, TokenFPFromContext(ctx))
	if err != nil {
		if errors.Is(err, storage.ErrConflict) {
			return apiErr("版本已前移（请刷新后重试）"), http.StatusConflict
		}
		s.log().Error("argus.rpolicy.publish_failed", "error", err.Error())
		return apiErr("发布失败（内部错误）"), http.StatusInternalServerError
	}
	s.audit(ctx, "reviewpolicy.publish", "policy_id", policyID, "version", v.Version)
	np, err := s.Store.GetReviewPolicy(ctx, policyID)
	if err != nil {
		return rpolicyGetErr(err)
	}
	return &argus.PublishReviewPolicyResponse{
		Policy:  toIDLReviewPolicy(np),
		Version: toIDLReviewPolicyVersion(v),
	}, http.StatusOK
}

func rollbackReviewPolicySvc(s *Service, ctx context.Context, policyID string, version int, note string) (any, int) {
	// 前缀 "rollback→vN: " 计入总量（rollback 会拼前缀落库）
	if len("rollback→v100: ")+len(note) > rpolicyNoteMaxBytes {
		return apiErr("note 超过 255 字节上限（含回滚前缀）"), http.StatusBadRequest
	}
	if !canManage(ctx) {
		rpolicyAdminDeny(s, ctx, "rollback", policyID)
		return apiErr("需要平台管理权（admin）"), http.StatusForbidden
	}
	if version < 1 {
		return apiErr("version 需 ≥1"), http.StatusBadRequest
	}
	p, err := s.Store.GetReviewPolicy(ctx, policyID)
	if err != nil {
		return rpolicyGetErr(err)
	}
	src, err := s.Store.GetReviewPolicyVersion(ctx, policyID, version)
	if err != nil {
		return rpolicyGetErr(err)
	}
	// 复校验（P2-3③）：历史快照可能含现行词表已废值/损坏配置——回滚也是
	// 发布，与 publish 同一道 fail-closed 门（绕过复校验 = 脏配置上 head）。
	if _, perr := rpolicy.ParseConfig([]byte(src.ConfigJSON)); perr != nil {
		return apiErr("回滚源配置校验失败（拒绝回滚）: " + perr.Error()), http.StatusBadRequest
	}
	// 回滚 = 单事务发布新 head（publish 事务内同步工作副本 config_json，
	// 历史不改写）。原「先 UpdateReviewPolicy 再 Publish」两步不原子：
	// 第一步落库后 CAS 失败即留下「工作副本已改写、head 未动」的分叉态，
	// 且第一步写回不经校验（P2-3③）。
	v, err := s.Store.PublishReviewPolicyVersion(ctx, policyID, p.CurrentVersion,
		src.ConfigJSON, "rollback→v"+strconv.Itoa(version)+": "+note, TokenFPFromContext(ctx))
	if err != nil {
		if errors.Is(err, storage.ErrConflict) {
			return apiErr("版本已前移（请刷新后重试）"), http.StatusConflict
		}
		s.log().Error("argus.rpolicy.rollback_failed", "error", err.Error())
		return apiErr("回滚失败（内部错误）"), http.StatusInternalServerError
	}
	s.audit(ctx, "reviewpolicy.rollback", "policy_id", policyID, "from_version", version, "to_version", v.Version)
	np, err := s.Store.GetReviewPolicy(ctx, policyID)
	if err != nil {
		return rpolicyGetErr(err)
	}
	return &argus.RollbackReviewPolicyResponse{
		Policy:  toIDLReviewPolicy(np),
		Version: toIDLReviewPolicyVersion(v),
	}, http.StatusOK
}

func listReviewPolicyVersionsSvc(s *Service, ctx context.Context, policyID string, limit, offset int) (any, int) {
	if strings.TrimSpace(policyID) == "" {
		return apiErr("policyId 不能为空"), http.StatusBadRequest
	}
	if limit <= 0 {
		limit = 50
	}
	items, total, err := s.Store.ListReviewPolicyVersions(ctx, policyID, limit, offset)
	if err != nil {
		s.log().Error("argus.rpolicy.versions_failed", "error", err.Error())
		return apiErr("版本历史读取失败（内部错误）"), http.StatusInternalServerError
	}
	out := make([]*argus.ReviewPolicyVersion, 0, len(items))
	for i := range items {
		out = append(out, toIDLReviewPolicyVersion(&items[i]))
	}
	return &argus.ListReviewPolicyVersionsResponse{Items: out, Total: total}, http.StatusOK
}
