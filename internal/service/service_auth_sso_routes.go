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
	"github.com/cloudwego/hertz/pkg/protocol"
	mw "github.com/oekit/middleware"
)

// ssoRequestHTTPS 判断当前请求是否经 HTTPS 到达（直连 TLS 或反代 X-Forwarded-Proto）。
func ssoRequestHTTPS(c *app.RequestContext) bool {
	if strings.EqualFold(string(c.Request.URI().Scheme()), "https") {
		return true
	}
	return strings.EqualFold(strings.TrimSpace(string(c.Request.Header.Peek("X-Forwarded-Proto"))), "https")
}

// ssoPublicMessage 收敛回调错误文案：自有业务提示原样返回，其余统一为固定文案。
func ssoPublicMessage(err error) string {
	if err == nil {
		return "SSO 登录失败，请重新登录"
	}
	msg := err.Error()
	for _, keep := range []string{
		"邮箱域名不在企业允许清单内",
		"已绑定其他 SSO 身份",
		"已被管理员停用",
		"已被本地账号占用",
		"缺少稳定用户标识",
		"统一认证暂不可用",
		"统一认证换票失败",
		"SSO 登录会话无效",
		"SSO state 无效",
	} {
		if strings.Contains(msg, keep) {
			if strings.Contains(msg, "state 无效") {
				return "SSO 登录会话无效或已过期，请重新发起登录"
			}
			return msg
		}
	}
	return "SSO 登录失败，请重新登录"
}

// RegisterSSORoutes 注册企业 OIDC/OAuth2 SSO 端点（不挂 BearerMiddleware）。
func RegisterSSORoutes(h *server.Hertz, s *Service) {
	if h == nil || s == nil {
		return
	}
	h.GET("/auth/sso/config", func(ctx context.Context, c *app.RequestContext) {
		c.JSON(http.StatusOK, ssoPublicConfig(s))
	})
	h.GET("/auth/sso/login", func(ctx context.Context, c *app.RequestContext) {
		target, state, binding, err := startSSOLogin(s, ctx, c.Query("redirect"))
		if err != nil {
			s.log().Warn("argus.auth.sso_login_failed", "error", err.Error())
			mw.ErrorResp(c, http.StatusServiceUnavailable, "企业单点登录暂时不可用")
			return
		}
		c.SetCookie(ssoBindingCookieName(state), binding, int(ssoStateTTL.Seconds()), "/", "",
			protocol.CookieSameSiteLaxMode, ssoRequestHTTPS(c), true)
		c.Redirect(http.StatusFound, []byte(target))
	})
	h.GET("/auth/sso/callback", func(ctx context.Context, c *app.RequestContext) {
		ctx = ContextWithClientMeta(ctx, ClientMeta{
			IP:        c.ClientIP(),
			UserAgent: string(c.UserAgent()),
		})
		code := c.Query("code")
		state := c.Query("state")
		binding := ""
		if state != "" {
			cookieName := ssoBindingCookieName(state)
			binding = string(c.Cookie(cookieName))
			c.SetCookie(cookieName, "", -1, "/", "", protocol.CookieSameSiteLaxMode, ssoRequestHTTPS(c), true)
		}
		if errCode := strings.TrimSpace(c.Query("error")); errCode != "" {
			discardSSOState(ctx, s, state)
			s.log().Warn("argus.auth.sso_callback_error", "error", errCode)
			c.Redirect(http.StatusFound, []byte("/login?sso_error="+url.QueryEscape(ssoCallbackErrorMessage(errCode))))
			return
		}
		if code == "" || state == "" {
			c.Redirect(http.StatusFound, []byte("/login?sso_error="+url.QueryEscape("授权回调缺少必要参数，请重新登录")))
			return
		}
		ssoCode, redirectPath, err := completeSSOCallback(s, ctx, code, state, binding)
		if err != nil {
			s.log().Warn("argus.auth.sso_callback_failed", "error", err.Error())
			c.Redirect(http.StatusFound, []byte("/login?sso_error="+url.QueryEscape(ssoPublicMessage(err))))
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
