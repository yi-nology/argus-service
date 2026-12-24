// service_auth_manage.go —— 账号全生命周期管理服务面：
// 改密 / 停启用（秒级下线）/ 改角色 / 重置密码 / 强踢会话 / 撤销待接受邀请。
package service

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/yi-nology/argus/internal/storage"
)

// ChangeOwnPassword POST /auth/password：已登录会话用户修改自身密码并吊销其他活跃会话。
func (s *Service) ChangeOwnPassword(ctx context.Context, oldPassword, newPassword string) (map[string]any, int) {
	return changeOwnPassword(s, ctx, oldPassword, newPassword)
}

func changeOwnPassword(s *Service, ctx context.Context, oldPassword, newPassword string) (map[string]any, int) {
	if s.Store == nil {
		return nil, http.StatusServiceUnavailable
	}
	username, _, ok := SessionFromContext(ctx)
	if !ok || username == "" {
		return map[string]any{"error": "静态令牌不支持修改密码，请使用个人账号登录后操作"}, http.StatusBadRequest
	}
	if oldPassword == "" || newPassword == "" {
		return map[string]any{"error": "旧密码与新密码均不能为空"}, http.StatusBadRequest
	}
	u, err := s.Store.Auths().VerifyLogin(ctx, username, oldPassword)
	if err != nil {
		return map[string]any{"error": "当前密码不正确"}, http.StatusUnauthorized
	}
	if err := s.Store.Auths().UpdateUserPassword(ctx, u.ID, newPassword, TokenRawFromContext(ctx)); err != nil {
		return map[string]any{"error": err.Error()}, http.StatusBadRequest
	}
	s.audit(ctx, "auth.password_changed", "username", username)
	return map[string]any{"changed": true, "username": username}, http.StatusOK
}

// SetMemberDisabled PUT /auth/members/:username/status：停用或恢复成员账号（停用即强踢会话）。
func (s *Service) SetMemberDisabled(ctx context.Context, username string, disabled bool) (map[string]any, int) {
	return setMemberDisabled(s, ctx, username, disabled)
}

func setMemberDisabled(s *Service, ctx context.Context, username string, disabled bool) (map[string]any, int) {
	if !canManage(ctx) {
		authzDeniedMetric(ctx, "/auth/members/status")
		return map[string]any{"error": "仅管理员可停用或恢复成员账号"}, http.StatusForbidden
	}
	if s.Store == nil {
		return nil, http.StatusServiceUnavailable
	}
	target := strings.TrimSpace(username)
	if target == "" {
		return map[string]any{"error": "username 必填"}, http.StatusBadRequest
	}
	if actor, _, ok := SessionFromContext(ctx); ok && strings.EqualFold(actor, target) && disabled {
		return map[string]any{"error": "禁止停用当前登录的管理员账号"}, http.StatusBadRequest
	}
	if errResp, status := rejectPeerAdminBySessionAdmin(ctx, s, target); status != 0 {
		return errResp, status
	}
	u, revoked, err := s.Store.Auths().SetUserDisabled(ctx, target, disabled)
	if err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			return map[string]any{"error": "成员不存在：" + target}, http.StatusNotFound
		}
		s.log().Error("argus.auth.member_status_failed", "target", target, "error", err.Error())
		return map[string]any{"error": "更新成员状态失败"}, http.StatusInternalServerError
	}
	s.audit(ctx, "auth.member_status", "target", u.Username, "disabled", disabled, "revoked_sessions", revoked)
	return map[string]any{
		"username": u.Username, "disabled": u.Disabled, "revoked_sessions": revoked,
	}, http.StatusOK
}

// UpdateMemberRole PUT /auth/members/:username/role：修改成员角色并强踢活跃会话刷新权限。
func (s *Service) UpdateMemberRole(ctx context.Context, username, newRole string) (map[string]any, int) {
	return updateMemberRole(s, ctx, username, newRole)
}

func updateMemberRole(s *Service, ctx context.Context, username, newRole string) (map[string]any, int) {
	if !canManage(ctx) {
		authzDeniedMetric(ctx, "/auth/members/role")
		return map[string]any{"error": "仅管理员可修改成员角色"}, http.StatusForbidden
	}
	if s.Store == nil {
		return nil, http.StatusServiceUnavailable
	}
	target := strings.TrimSpace(username)
	role := strings.TrimSpace(newRole)
	if target == "" || !storage.ValidRole(role) {
		return map[string]any{"error": "username 非空且 role 须为 viewer/operator/maintainer/auditor/admin"}, http.StatusBadRequest
	}
	actor, actorRole, hasSession := SessionFromContext(ctx)
	if hasSession && strings.EqualFold(actor, target) {
		return map[string]any{"error": "禁止修改自身角色"}, http.StatusBadRequest
	}
	// 会话管理员不可篡改其他 admin 角色（与停用/重置/强踢同一边界）。
	if errResp, status := rejectPeerAdminBySessionAdmin(ctx, s, target); status != 0 {
		return errResp, status
	}
	// 非静态超管的会话管理员不得提权授予 admin（与邀请永不授 admin 同纪律）
	if hasSession && actorRole == storage.RoleAdmin && role == storage.RoleAdmin {
		return map[string]any{"error": "会话管理员不可授予 admin 角色（需由部署超管操作）"}, http.StatusForbidden
	}
	u, revoked, err := s.Store.Auths().UpdateUserRole(ctx, target, role)
	if err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			return map[string]any{"error": "成员不存在：" + target}, http.StatusNotFound
		}
		s.log().Error("argus.auth.member_role_failed", "target", target, "error", err.Error())
		return map[string]any{"error": "更新成员角色失败"}, http.StatusInternalServerError
	}
	s.audit(ctx, "auth.member_role", "target", u.Username, "role", u.Role, "revoked_sessions", revoked)
	return map[string]any{
		"username": u.Username, "role": u.Role, "revoked_sessions": revoked,
	}, http.StatusOK
}

// ResetMemberPassword POST /auth/members/:username/reset-password：管理员重置密码并强踢会话。
// newPassword 为空时自动生成 16 位高强度随机密码并一次性返回。
func (s *Service) ResetMemberPassword(ctx context.Context, username, newPassword string) (map[string]any, int) {
	return resetMemberPassword(s, ctx, username, newPassword)
}

func resetMemberPassword(s *Service, ctx context.Context, username, newPassword string) (map[string]any, int) {
	if !canManage(ctx) {
		authzDeniedMetric(ctx, "/auth/members/reset-password")
		return map[string]any{"error": "仅管理员可重置成员密码"}, http.StatusForbidden
	}
	if s.Store == nil {
		return nil, http.StatusServiceUnavailable
	}
	target := strings.TrimSpace(username)
	u, err := s.Store.Auths().GetUserByUsername(ctx, target)
	if err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			return map[string]any{"error": "成员不存在：" + target}, http.StatusNotFound
		}
		return map[string]any{"error": "查询成员失败"}, http.StatusInternalServerError
	}
	if errResp, status := rejectPeerAdminTarget(ctx, u); status != 0 {
		return errResp, status
	}
	generated := false
	pwd := newPassword
	if pwd == "" {
		pwd, err = storage.GenerateStrongPassword()
		if err != nil {
			return map[string]any{"error": "生成随机密码失败"}, http.StatusInternalServerError
		}
		generated = true
	}
	if err := s.Store.Auths().UpdateUserPassword(ctx, u.ID, pwd, ""); err != nil {
		return map[string]any{"error": err.Error()}, http.StatusBadRequest
	}
	s.audit(ctx, "auth.password_reset", "target", u.Username, "generated", generated)
	resp := map[string]any{"username": u.Username, "reset": true}
	if generated {
		resp["temporary_password"] = pwd
	}
	return resp, http.StatusOK
}

// RevokeMemberSessions POST /auth/members/:username/revoke-sessions：强制下线该成员全部活跃会话。
func (s *Service) RevokeMemberSessions(ctx context.Context, username string) (map[string]any, int) {
	return revokeMemberSessions(s, ctx, username)
}

func revokeMemberSessions(s *Service, ctx context.Context, username string) (map[string]any, int) {
	if !canManage(ctx) {
		authzDeniedMetric(ctx, "/auth/members/revoke-sessions")
		return map[string]any{"error": "仅管理员可强踢成员会话"}, http.StatusForbidden
	}
	if s.Store == nil {
		return nil, http.StatusServiceUnavailable
	}
	target := strings.TrimSpace(username)
	u, err := s.Store.Auths().GetUserByUsername(ctx, target)
	if err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			return map[string]any{"error": "成员不存在：" + target}, http.StatusNotFound
		}
		return map[string]any{"error": "查询成员失败"}, http.StatusInternalServerError
	}
	if errResp, status := rejectPeerAdminTarget(ctx, u); status != 0 {
		return errResp, status
	}
	n, err := s.Store.Auths().RevokeUserSessions(ctx, u.ID)
	if err != nil {
		return map[string]any{"error": "吊销会话失败"}, http.StatusInternalServerError
	}
	s.audit(ctx, "auth.sessions_revoked", "target", u.Username, "revoked_sessions", n)
	return map[string]any{"username": u.Username, "revoked_sessions": n}, http.StatusOK
}

// rejectPeerAdminBySessionAdmin 防止会话管理员（非静态部署超管）停用同档 admin 账号。
func rejectPeerAdminBySessionAdmin(ctx context.Context, s *Service, target string) (map[string]any, int) {
	_, actorRole, hasSession := SessionFromContext(ctx)
	if !hasSession || actorRole != storage.RoleAdmin {
		return nil, 0
	}
	u, err := s.Store.Auths().GetUserByUsername(ctx, target)
	if err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			return map[string]any{"error": "成员不存在：" + target}, http.StatusNotFound
		}
		return map[string]any{"error": "查询成员失败"}, http.StatusInternalServerError
	}
	return rejectPeerAdminTarget(ctx, u)
}

// rejectPeerAdminTarget 与 updateMemberRole 的提权边界对齐：会话管理员不可篡改/停用/重置/强踢其他 admin。
func rejectPeerAdminTarget(ctx context.Context, target *storage.User) (map[string]any, int) {
	if target == nil {
		return nil, 0
	}
	_, actorRole, hasSession := SessionFromContext(ctx)
	if hasSession && actorRole == storage.RoleAdmin && target.Role == storage.RoleAdmin {
		return map[string]any{"error": "会话管理员不可操作其他 admin 账号（需由部署超管操作）"}, http.StatusForbidden
	}
	return nil, 0
}

// RevokeInvite DELETE /auth/invites/:id：撤销尚未使用的待接受邀请。
func (s *Service) RevokeInvite(ctx context.Context, inviteID string) (map[string]any, int) {
	return revokeInvite(s, ctx, inviteID)
}

func revokeInvite(s *Service, ctx context.Context, inviteID string) (map[string]any, int) {
	if !canManage(ctx) {
		authzDeniedMetric(ctx, "/auth/invites/revoke")
		return map[string]any{"error": "仅管理员可撤销邀请"}, http.StatusForbidden
	}
	if s.Store == nil {
		return nil, http.StatusServiceUnavailable
	}
	deleted, err := s.Store.Auths().RevokeInvite(ctx, inviteID)
	if err != nil {
		return map[string]any{"error": err.Error()}, http.StatusBadRequest
	}
	if !deleted {
		return map[string]any{"error": "邀请不存在或已被使用"}, http.StatusNotFound
	}
	s.audit(ctx, "auth.invite_revoked", "invite_id", inviteID)
	return map[string]any{"invite_id": inviteID, "revoked": true}, http.StatusOK
}
