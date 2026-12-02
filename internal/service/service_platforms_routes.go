// service_platforms_routes.go —— 平台账户管理面路由注册（v8.11.0，导出给
// main.go registerCustom 接线）+ 授权门矩阵。参考 git-ferry 平台管理语义：
// CRUD + 连接测试，凭据 write-only。
//
// 手挂而不进 idl/argus.thrift（learnings 同判据）：平台账户是实例运维面，
// 不属既有 IDL service 块契约；对外契约产物是 docs/api/openapi.yaml
// （scripts/openapi-gen 的 custom 段收录本组路由）。
package service

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"
	mw "github.com/oekit/middleware"
)

// platformsAuthz 已退役（v8.12.0 死导出清偿）：授权判定统一在方法内 canManage
// （与 /auth/invites 同门），清单本身零消费——同 LearningsAuthzMatrix 清偿先例。
// 路由授权语义：五路由全挂 BearerMiddleware + admin 档（canManage）二次判定。

// RegisterPlatformsRoutes 平台账户管理面路由注册。
//
// 接线（main.go registerCustom 内）：
//
//	service.RegisterPlatformsRoutes(h, svc)
//
// 鉴权：五路由全挂 BearerMiddleware；admin 档（canManage）在方法内二次判定
// ——与 /auth/invites 同门（静态 admin token=部署超管，会话 admin=实例管理）。
func RegisterPlatformsRoutes(h *server.Hertz, s *Service) {
	auth := s.BearerMiddleware()
	h.GET("/platforms", auth, platformsListHandler(s))
	h.POST("/platforms", auth, platformsCreateHandler(s))
	h.PUT("/platforms/:key", auth, platformsUpdateHandler(s))
	h.DELETE("/platforms/:key", auth, platformsDeleteHandler(s))
	h.POST("/platforms/:key/test", auth, platformsTestHandler(s))
	// v9.3.0 仓库发现关联批：平台账户凭据 → 平台侧仓库拉取 + tenant_repos 登记。
	h.GET("/console/platform-repos", auth, platformReposListHandler(s))
	h.POST("/console/platform-repos:register", auth, platformReposRegisterHandler(s))
	// v9.7.0 租户平台准入矩阵（/settings/tenants）。
	h.GET("/console/tenants", auth, tenantsListHandler(s))
	h.GET("/console/tenant-platforms", auth, tenantPlatformMatrixHandler(s))
	h.PUT("/console/tenant-platforms/:tenant/:platform", auth, tenantPlatformSetHandler(s))
	h.DELETE("/console/tenant-platforms/:tenant/:platform", auth, tenantPlatformResetHandler(s))
}

// tenantsListHandler GET /console/tenants：租户 ID 全集。
func tenantsListHandler(s *Service) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		data, status := s.ListKnownTenants(ctx)
		platformsReply(c, status, data)
	}
}

// tenantPlatformMatrixHandler GET /console/tenant-platforms：平台 × 租户矩阵。
func tenantPlatformMatrixHandler(s *Service) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		data, status := s.TenantPlatformMatrix(ctx)
		platformsReply(c, status, data)
	}
}

// tenantPlatformBody PUT /console/tenant-platforms/:tenant/:platform 的 body。
type tenantPlatformBody struct {
	Enabled bool `json:"enabled"`
}

// tenantPlatformSetHandler PUT：写显式开关（enabled 可为 false）。
func tenantPlatformSetHandler(s *Service) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		raw := c.Request.Body()
		if len(raw) == 0 {
			platformsReply(c, http.StatusBadRequest, map[string]any{"error": "body 需为 JSON 对象"})
			return
		}
		var body tenantPlatformBody
		if err := json.Unmarshal(raw, &body); err != nil {
			platformsReply(c, http.StatusBadRequest, map[string]any{"error": "body 需为 JSON 对象"})
			return
		}
		data, status := s.SetTenantPlatform(ctx, c.Param("tenant"), c.Param("platform"), body.Enabled)
		platformsReply(c, status, data)
	}
}

// tenantPlatformResetHandler DELETE：删除显式开关，恢复基线/profile 默认。
func tenantPlatformResetHandler(s *Service) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		data, status := s.ResetTenantPlatform(ctx, c.Param("tenant"), c.Param("platform"))
		platformsReply(c, status, data)
	}
}

// platformReposListHandler GET /console/platform-repos?platform=gitlab。
func platformReposListHandler(s *Service) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		data, status := s.ListPlatformRepos(ctx, string(c.Query("platform")))
		platformsReply(c, status, data)
	}
}

// platformReposRegisterHandler POST /console/platform-repos:register。
func platformReposRegisterHandler(s *Service) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		var in RegisterReposInput
		if err := json.Unmarshal(c.Request.Body(), &in); err != nil {
			mw.ErrorResp(c, http.StatusBadRequest, "请求体非法 JSON")
			return
		}
		data, status := s.RegisterPlatformRepos(ctx, in)
		platformsReply(c, status, data)
	}
}

// platformsBody PUT/POST /platforms 的 JSON body（凭据字段 write-only）。
type platformsBody struct {
	Key        string `json:"key"`
	Name       string `json:"name"`
	BaseURL    string `json:"base_url"`
	Token      string `json:"token"`
	WriteToken string `json:"write_token"`
	Secret     string `json:"secret"`
	TokenStyle string `json:"token_style"`
	SkipTLS    bool   `json:"skip_tls"`
	IsDefault  bool   `json:"is_default"`
}

func (b platformsBody) toInput() PlatformAccountInput {
	// 字段同构（同名同序同型），直接转换（staticcheck S1016）。
	return PlatformAccountInput(b)
}

// platformsListHandler GET /platforms：全量账户（掩码视图，无凭据明文）。
func platformsListHandler(s *Service) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		data, status := s.ListPlatformAccounts(ctx)
		platformsReply(c, status, data)
	}
}

// platformsCreateHandler POST /platforms：body 全量字段（token 必填）。
func platformsCreateHandler(s *Service) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		body, ok := platformsDecodeBody(c)
		if !ok {
			return
		}
		data, status := s.CreatePlatformAccount(ctx, body.toInput())
		platformsReply(c, status, data)
	}
}

// platformsUpdateHandler PUT /platforms/:key：凭据留空=保持原值。
func platformsUpdateHandler(s *Service) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		body, ok := platformsDecodeBody(c)
		if !ok {
			return
		}
		data, status := s.UpdatePlatformAccount(ctx, c.Param("key"), body.toInput())
		platformsReply(c, status, data)
	}
}

// platformsDeleteHandler DELETE /platforms/:key。
func platformsDeleteHandler(s *Service) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		data, status := s.DeletePlatformAccount(ctx, c.Param("key"))
		platformsReply(c, status, data)
	}
}

// platformsTestHandler POST /platforms/:key/test：连通性 + 能力面实测。
func platformsTestHandler(s *Service) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		data, status := s.TestPlatformAccount(ctx, c.Param("key"))
		platformsReply(c, status, data)
	}
}

// platformsDecodeBody JSON body 解码（失败 400 并本地收口回执）。
func platformsDecodeBody(c *app.RequestContext) (platformsBody, bool) {
	var body platformsBody
	raw := c.Request.Body()
	if len(raw) == 0 {
		platformsReply(c, http.StatusBadRequest, map[string]any{"error": "body 需为 JSON 对象"})
		return body, false
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		platformsReply(c, http.StatusBadRequest, map[string]any{"error": "body 需为 JSON 对象"})
		return body, false
	}
	return body, true
}

// platformsReply 响应壳（learningsReply 同语义）：200 → SuccessRespMsg；
// 其余 → ErrorResp 并透出 map{"error"} 可操作原因。
func platformsReply(c *app.RequestContext, status int, data any) {
	if status == http.StatusOK {
		mw.SuccessRespMsg(c, data, "ok")
		return
	}
	msg := "platforms 操作失败"
	if m, ok := data.(map[string]any); ok {
		if e, ok := m["error"].(string); ok && e != "" {
			msg = e
		}
	}
	// 错误体脱敏（logredact）：凭据不进错误回显。
	mw.ErrorResp(c, status, strings.TrimSpace(msg))
}
