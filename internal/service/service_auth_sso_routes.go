// service_auth_sso_routes.go —— 企业 SSO 路由注册（公开端点：config/login/callback/exchange）。
package service

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"
	mw "github.com/oekit/middleware"
)

// RegisterSSORoutes 注册企业 OIDC/OAuth2 SSO 端点（不挂 BearerMiddleware）。
func RegisterSSORoutes(h *server.Hertz, s *Service) {
	if h == nil || s == nil {
		return
	}
	h.GET("/auth/sso/config", func(ctx context.Context, c *app.RequestContext) {
		c.JSON(http.StatusOK, ssoPublicConfig(s))
	})
	h.GET("/auth/sso/login", func(ctx context.Context, c *app.RequestContext) {
		target, err := startSSOLogin(s, ctx, c.Query("redirect"))
		if err != nil {
			mw.ErrorResp(c, http.StatusServiceUnavailable, err.Error())
			return
		}
		c.Redirect(http.StatusFound, []byte(target))
	})
	h.GET("/auth/sso/callback", func(ctx context.Context, c *app.RequestContext) {
		ctx = ContextWithClientMeta(ctx, ClientMeta{
			IP:        c.ClientIP(),
			UserAgent: string(c.UserAgent()),
		})
		code := c.Query("code")
		state := c.Query("state")
		if errCode := strings.TrimSpace(c.Query("error")); errCode != "" {
			discardSSOState(ctx, s, state)
			s.log().Warn("argus.auth.sso_callback_error", "error", errCode)
			c.Redirect(http.StatusFound, []byte("/login?sso_error="+url.QueryEscape(ssoCallbackErrorMessage(errCode, c.Query("error_description")))))
			return
		}
		if code == "" || state == "" {
			c.Redirect(http.StatusFound, []byte("/login?sso_error="+url.QueryEscape("授权回调缺少 code 或 state")))
			return
		}
		ssoCode, redirectPath, err := completeSSOCallback(s, ctx, code, state)
		if err != nil {
			s.log().Warn("argus.auth.sso_callback_failed", "error", err.Error())
			c.Redirect(http.StatusFound, []byte("/login?sso_error="+url.QueryEscape(err.Error())))
			return
		}
		q := url.Values{}
		q.Set("sso_code", ssoCode)
		if redirectPath != "" && redirectPath != "/dashboard" {
			q.Set("from", redirectPath)
		}
		c.Redirect(http.StatusFound, []byte("/login?"+q.Encode()))
	})
	h.POST("/auth/sso/exchange", func(ctx context.Context, c *app.RequestContext) {
		var body struct {
			Code string `json:"code"`
		}
		if err := json.Unmarshal(c.Request.Body(), &body); err != nil {
			mw.ErrorResp(c, http.StatusBadRequest, "请求体 JSON 格式错误")
			return
		}
		resp, ok := consumeSSOExchange(ctx, s, body.Code)
		if !ok {
			mw.ErrorResp(c, http.StatusUnauthorized, "SSO 登录凭证无效或已过期，请重新登录")
			return
		}
		c.JSON(http.StatusOK, resp)
	})
}
