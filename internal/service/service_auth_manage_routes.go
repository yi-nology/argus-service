// service_auth_manage_routes.go —— 账号全生命周期管理路由注册（与 RegisterPlatformsRoutes 同款手挂面）。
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

// RegisterAuthManageRoutes 注册成员全生命周期与个人改密路由（均挂 BearerMiddleware）。
func RegisterAuthManageRoutes(h *server.Hertz, s *Service) {
	if h == nil || s == nil {
		return
	}
	auth := s.BearerMiddleware()
	h.POST("/auth/password", auth, authChangePasswordHandler(s))
	h.PUT("/auth/members/:username/status", auth, authMemberStatusHandler(s))
	h.PUT("/auth/members/:username/role", auth, authMemberRoleHandler(s))
	h.POST("/auth/members/:username/reset-password", auth, authMemberResetPwdHandler(s))
	h.POST("/auth/members/:username/revoke-sessions", auth, authMemberRevokeSessionsHandler(s))
	h.DELETE("/auth/invites/:id", auth, authRevokeInviteHandler(s))
}

func authChangePasswordHandler(s *Service) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		var body struct {
			OldPassword string `json:"old_password"`
			NewPassword string `json:"new_password"`
		}
		if err := json.Unmarshal(c.Request.Body(), &body); err != nil {
			mw.ErrorResp(c, http.StatusBadRequest, "请求体 JSON 格式错误")
			return
		}
		raw := strings.TrimPrefix(string(c.GetHeader("Authorization")), "Bearer ")
		ctx = ContextWithTokenRaw(ctx, strings.TrimSpace(raw))
		data, status := s.ChangeOwnPassword(ctx, body.OldPassword, body.NewPassword)
		respondJSON(c, data, status)
	}
}

func authMemberStatusHandler(s *Service) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		var body struct {
			Disabled bool `json:"disabled"`
		}
		if err := json.Unmarshal(c.Request.Body(), &body); err != nil {
			mw.ErrorResp(c, http.StatusBadRequest, "请求体 JSON 格式错误")
			return
		}
		data, status := s.SetMemberDisabled(ctx, c.Param("username"), body.Disabled)
		respondJSON(c, data, status)
	}
}

func authMemberRoleHandler(s *Service) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		var body struct {
			Role string `json:"role"`
		}
		if err := json.Unmarshal(c.Request.Body(), &body); err != nil {
			mw.ErrorResp(c, http.StatusBadRequest, "请求体 JSON 格式错误")
			return
		}
		data, status := s.UpdateMemberRole(ctx, c.Param("username"), body.Role)
		respondJSON(c, data, status)
	}
}

func authMemberResetPwdHandler(s *Service) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		var body struct {
			NewPassword string `json:"new_password"`
		}
		if raw := c.Request.Body(); len(raw) > 0 {
			if err := json.Unmarshal(raw, &body); err != nil {
				mw.ErrorResp(c, http.StatusBadRequest, "请求体 JSON 格式错误")
				return
			}
		}
		data, status := s.ResetMemberPassword(ctx, c.Param("username"), body.NewPassword)
		respondJSON(c, data, status)
	}
}

func authMemberRevokeSessionsHandler(s *Service) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		data, status := s.RevokeMemberSessions(ctx, c.Param("username"))
		respondJSON(c, data, status)
	}
}

func authRevokeInviteHandler(s *Service) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		data, status := s.RevokeInvite(ctx, c.Param("id"))
		respondJSON(c, data, status)
	}
}

func respondJSON(c *app.RequestContext, data map[string]any, status int) {
	if status >= 400 {
		msg := "操作失败"
		if data != nil {
			if e, ok := data["error"].(string); ok && e != "" {
				msg = e
			}
		}
		mw.ErrorResp(c, status, msg)
		return
	}
	c.JSON(status, data)
}
