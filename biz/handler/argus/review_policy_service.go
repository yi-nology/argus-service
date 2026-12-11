// review_policy_service.go handler 体为 hz 保留区：绑定 → Svc → 响应壳
// （#16 后半 / V13.4 批次 2）。配置体（create/update）是原始 JSON + 服务层
// rpolicy.ParseConfig 严格校验（与 /bots、/workflows、/harness-profiles 同范式）；
// hz 对多参方法只绑定第一个参数，query 手读。
// 鉴权在 middleware（全组 authMw；写 admin 档由 requiredScope("/review-policies")
// 收口，登记见 service_auth.go/service_authorizer.go）。

package argus

import (
	"context"
	"encoding/json"
	"strconv"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/protocol/consts"
	mw "github.com/oekit/middleware"
	argus "github.com/yi-nology/argus/biz/model/argus"
)

// maxReviewPolicyBody 策略配置 JSON 上限（与 rpolicy.MaxConfigBytes 同值；
// handler 早退避免超大 body 进入服务层）。
const maxReviewPolicyBody = 64 << 10

// readReviewPolicyBody 读取并限长请求体（失败已回复）。
func readReviewPolicyBody(c *app.RequestContext) ([]byte, bool) {
	body := c.Request.Body()
	if len(body) == 0 {
		mw.ErrorResp(c, consts.StatusBadRequest, "请求体为空")
		return nil, false
	}
	if len(body) > maxReviewPolicyBody {
		mw.ErrorResp(c, consts.StatusBadRequest, "请求体超过 64KB 上限")
		return nil, false
	}
	return body, true
}

// CreateReviewPolicy 创建草稿（POST /review-policies）。
// @router /review-policies [POST]
func CreateReviewPolicy(ctx context.Context, c *app.RequestContext) {
	if !ensureSvc(c) {
		return
	}
	body, ok := readReviewPolicyBody(c)
	if !ok {
		return
	}
	resp, status := Svc.CreateReviewPolicy(ctx, body)
	reply(c, status, resp, "创建审查策略失败")
}

// ListReviewPolicies 列表（GET /review-policies）。
// @router /review-policies [GET]
func ListReviewPolicies(ctx context.Context, c *app.RequestContext) {
	if !ensureSvc(c) {
		return
	}
	req := &argus.ListReviewPoliciesRequest{}
	if v := c.Query("status"); v != "" {
		req.Status = &v
	}
	if v := c.Query("query"); v != "" {
		req.Query = &v
	}
	if v := c.Query("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			lim := int32(n)
			req.Limit = &lim
		}
	}
	if v := c.Query("offset"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			off := int32(n)
			req.Offset = &off
		}
	}
	resp, status := Svc.ListReviewPolicies(ctx, req)
	reply(c, status, resp, "查询审查策略列表失败")
}

// GetReviewPolicy 详情（GET /review-policies/:policyId）。
// @router /review-policies/:policyId [GET]
func GetReviewPolicy(ctx context.Context, c *app.RequestContext) {
	if !ensureSvc(c) {
		return
	}
	policyID := c.Param("policyId")
	if policyID == "" {
		mw.ErrorResp(c, consts.StatusBadRequest, "缺少 policyId")
		return
	}
	resp, status := Svc.GetReviewPolicy(ctx, policyID)
	reply(c, status, resp, "查询审查策略失败")
}

// UpdateReviewPolicy 更新工作副本（PUT /review-policies/:policyId）。
// @router /review-policies/:policyId [PUT]
func UpdateReviewPolicy(ctx context.Context, c *app.RequestContext) {
	if !ensureSvc(c) {
		return
	}
	policyID := c.Param("policyId")
	if policyID == "" {
		mw.ErrorResp(c, consts.StatusBadRequest, "缺少 policyId")
		return
	}
	body, ok := readReviewPolicyBody(c)
	if !ok {
		return
	}
	resp, status := Svc.UpdateReviewPolicy(ctx, policyID, body)
	reply(c, status, resp, "更新审查策略失败")
}

// DeleteReviewPolicy 软删除（DELETE /review-policies/:policyId）。
// @router /review-policies/:policyId [DELETE]
func DeleteReviewPolicy(ctx context.Context, c *app.RequestContext) {
	if !ensureSvc(c) {
		return
	}
	policyID := c.Param("policyId")
	if policyID == "" {
		mw.ErrorResp(c, consts.StatusBadRequest, "缺少 policyId")
		return
	}
	resp, status := Svc.DeleteReviewPolicy(ctx, policyID)
	reply(c, status, resp, "删除审查策略失败")
}

// PublishReviewPolicy 发布新版本（POST /review-policies/:policyId/publish）。
// @router /review-policies/:policyId/publish [POST]
func PublishReviewPolicy(ctx context.Context, c *app.RequestContext) {
	if !ensureSvc(c) {
		return
	}
	policyID := c.Param("policyId")
	if policyID == "" {
		mw.ErrorResp(c, consts.StatusBadRequest, "缺少 policyId")
		return
	}
	resp, status := Svc.PublishReviewPolicy(ctx, policyID, c.Query("note"))
	reply(c, status, resp, "发布审查策略失败")
}

// RollbackReviewPolicy 回滚到指定版本（POST /review-policies/:policyId/rollback）。
// @router /review-policies/:policyId/rollback [POST]
func RollbackReviewPolicy(ctx context.Context, c *app.RequestContext) {
	if !ensureSvc(c) {
		return
	}
	policyID := c.Param("policyId")
	if policyID == "" {
		mw.ErrorResp(c, consts.StatusBadRequest, "缺少 policyId")
		return
	}
	version, err := strconv.Atoi(c.Query("version"))
	if err != nil || version < 1 {
		mw.ErrorResp(c, consts.StatusBadRequest, "version 需为 ≥1 的整数")
		return
	}
	resp, status := Svc.RollbackReviewPolicy(ctx, policyID, version, c.Query("note"))
	reply(c, status, resp, "回滚审查策略失败")
}

// ListReviewPolicyVersions 版本历史（GET /review-policies/:policyId/versions）。
// @router /review-policies/:policyId/versions [GET]
func ListReviewPolicyVersions(ctx context.Context, c *app.RequestContext) {
	if !ensureSvc(c) {
		return
	}
	policyID := c.Param("policyId")
	if policyID == "" {
		mw.ErrorResp(c, consts.StatusBadRequest, "缺少 policyId")
		return
	}
	limit, offset := 50, 0
	if v := c.Query("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			limit = n
		}
	}
	if v := c.Query("offset"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			offset = n
		}
	}
	resp, status := Svc.ListReviewPolicyVersions(ctx, policyID, limit, offset)
	reply(c, status, resp, "查询版本历史失败")
}

// UpsertReviewPolicyBinding 绑定仓库坐标（PUT /repo-policy-binding）。
// @router /repo-policy-binding [PUT]
func UpsertReviewPolicyBinding(ctx context.Context, c *app.RequestContext) {
	if !ensureSvc(c) {
		return
	}
	body, ok := readReviewPolicyBody(c)
	if !ok {
		return
	}
	req := &argus.UpsertReviewPolicyBindingRequest{}
	if err := json.Unmarshal(body, req); err != nil {
		mw.ErrorResp(c, consts.StatusBadRequest, "请求体 JSON 解析失败")
		return
	}
	resp, status := Svc.UpsertReviewPolicyBinding(ctx, req)
	reply(c, status, resp, "绑定审查策略失败")
}

// GetReviewPolicyBinding 查坐标绑定（GET /repo-policy-binding）。
// @router /repo-policy-binding [GET]
func GetReviewPolicyBinding(ctx context.Context, c *app.RequestContext) {
	if !ensureSvc(c) {
		return
	}
	resp, status := Svc.GetReviewPolicyBinding(ctx,
		c.Query("platform"), c.Query("owner"), c.Query("repo"))
	reply(c, status, resp, "查询绑定失败")
}

// ListReviewPolicyBindings 按 policy 列绑定（GET /repo-policy-bindings）。
// @router /repo-policy-bindings [GET]
func ListReviewPolicyBindings(ctx context.Context, c *app.RequestContext) {
	if !ensureSvc(c) {
		return
	}
	limit, offset := 50, 0
	if v := c.Query("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			limit = n
		}
	}
	if v := c.Query("offset"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			offset = n
		}
	}
	resp, status := Svc.ListReviewPolicyBindings(ctx, c.Query("policy_id"), limit, offset)
	reply(c, status, resp, "查询绑定列表失败")
}

// DeleteReviewPolicyBinding 解绑仓库坐标（DELETE /repo-policy-binding）。
// @router /repo-policy-binding [DELETE]
func DeleteReviewPolicyBinding(ctx context.Context, c *app.RequestContext) {
	if !ensureSvc(c) {
		return
	}
	resp, status := Svc.DeleteReviewPolicyBinding(ctx,
		c.Query("platform"), c.Query("owner"), c.Query("repo"))
	reply(c, status, resp, "解绑审查策略失败")
}
