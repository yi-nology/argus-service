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

// platformsAuthz 平台账户授权门矩阵（learningsAuthz 同形态，独立清单）。
// 全部 canManage（会话 admin 或部署超管）——平台凭证=实例主权，maintainer
// 不可及；测试连接同样是写面（会触发外呼）。
var platformsAuthz = []RouteAuthzRow{
	{"GET", "/platforms", AuthzGateExempt, "平台账户清单（admin canManage 判定在方法内；掩码视图）"},
	{"POST", "/platforms", AuthzGateExempt, "新建平台账户（admin canManage；凭据 write-only）"},
	{"PUT", "/platforms/:key", AuthzGateExempt, "更新平台账户（admin canManage；凭据留空=保持原值）"},
	{"DELETE", "/platforms/:key", AuthzGateExempt, "删除平台账户（admin canManage）"},
	{"POST", "/platforms/:key/test", AuthzGateExempt, "连接测试（admin canManage；外呼实测能力面）"},
}

// PlatformsAuthzMatrix 只读导出（e2e 门禁/文档对账用）。
func PlatformsAuthzMatrix() []RouteAuthzRow { return platformsAuthz }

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
	return PlatformAccountInput{
		Key: b.Key, Name: b.Name, BaseURL: b.BaseURL,
		Token: b.Token, WriteToken: b.WriteToken, Secret: b.Secret,
		TokenStyle: b.TokenStyle, SkipTLS: b.SkipTLS, IsDefault: b.IsDefault,
	}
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
