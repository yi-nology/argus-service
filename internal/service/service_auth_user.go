// service_auth_user.go —— 多用户登录/邀请/权限投影（T5）。
package service

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/oekit/pkg/ctxscope"

	argus "github.com/yi-nology/argus/biz/model/argus"
	"github.com/yi-nology/argus/internal/storage"
	"github.com/yi-nology/argus/internal/tenant"
)

// sessionTTL 会话有效期（24h；轮换/撤销走 logout）。
const sessionTTL = 24 * time.Hour

// inviteTTL 缺省邀请有效期。
const inviteTTL = 72 * time.Hour

// AuthLogin 用户名密码登录（POST /auth/login，公开）。
func (s *Service) AuthLogin(ctx context.Context, req *argus.AuthLoginRequest) (*argus.AuthLoginResponse, int) {
	return authLogin(s, ctx, req)
}

// AuthLogout 登出（POST /auth/logout，需登录）。
// (any, int)：错误路径带 apiErr 可读原因（#142）。
func (s *Service) AuthLogout(ctx context.Context) (any, int) {
	return authLogout(s, ctx)
}

// AuthMe 当前身份 + 权限投影（GET /auth/me，需登录）。
func (s *Service) AuthMe(ctx context.Context) (*argus.AuthMeResponse, int) {
	return authMe(s, ctx)
}

// AuthInvite 创建邀请（POST /auth/invites，admin）。
// (any, int)：错误路径带 apiErr 可读原因（#142，#139 同族收口）。
func (s *Service) AuthInvite(ctx context.Context, req *argus.AuthInviteRequest) (any, int) {
	return authInvite(s, ctx, req)
}

// AuthAcceptInvite 接受邀请（POST /auth/accept-invite，公开）。
func (s *Service) AuthAcceptInvite(ctx context.Context, req *argus.AuthAcceptInviteRequest) (any, int) {
	return authAcceptInvite(s, ctx, req)
}

func authLogin(s *Service, ctx context.Context, req *argus.AuthLoginRequest) (*argus.AuthLoginResponse, int) {
	if s.Store == nil {
		return nil, http.StatusServiceUnavailable
	}
	username := strings.TrimSpace(req.GetUsername())
	password := req.GetPassword()
	if username == "" || password == "" {
		return nil, http.StatusBadRequest
	}
	meta := ClientMetaFromContext(ctx)
	keys := loginGuardKeys(tenant.FromContext(ctx), username, meta.IP)
	guard := loginBruteOf(s)
	if locked, retryAfter := guard.checkLocked(ctx, keys...); locked {
		s.log().Warn("argus.auth.login_locked", "username", username, "ip", meta.IP,
			"retry_after_s", int(retryAfter.Seconds()))
		s.audit(ctx, "auth.login_locked", "username", username, "ip", meta.IP)
		return nil, http.StatusTooManyRequests
	}
	u, err := s.Store.Auths().VerifyLogin(ctx, username, password)
	if err != nil {
		if guard.recordFailure(ctx, keys...) {
			s.audit(ctx, "auth.login_locked", "username", username, "ip", meta.IP)
		}
		s.log().Warn("argus.auth.login_failed", "username", username, "ip", meta.IP, "error", err.Error())
		// 不区分「用户不存在/密码错」（防用户名枚举）。
		return nil, http.StatusUnauthorized
	}
	guard.recordSuccess(ctx, keys...)
	token, sess, err := s.Store.Auths().CreateSession(ctx, u.ID, u.Role, sessionTTL)
	if err != nil {
		s.log().Error("argus.auth.session_failed", "error", err.Error())
		return nil, http.StatusInternalServerError
	}
	s.audit(ctx, "auth.login", "username", u.Username, "role", u.Role)
	return &argus.AuthLoginResponse{
		Token: token, Username: u.Username, Role: u.Role,
		Scope: storage.RoleToScope(u.Role), ExpiresAt: sess.ExpiresAt.Unix(),
	}, http.StatusOK
}

func authLogout(s *Service, ctx context.Context) (any, int) {
	// raw token 由 handler 注入 ctx（已与鉴权中间件同用 StripBearer 口径）。
	raw := TokenRawFromContext(ctx)
	if raw == "" || s.Store == nil {
		return &argus.AuthLogoutResponse{Revoked: false}, http.StatusOK
	}
	// 登出前撤销上游 OIDC 授权链（best-effort；本地会话吊销不因上游失败而中止）。
	if sess, _, gerr := s.Store.Auths().GetSessionByToken(ctx, raw); gerr == nil && sess != nil {
		if refresh := s.Store.Auths().SessionSSORefresh(sess); refresh != "" {
			revokeUpstreamSSO(s, ctx, refresh)
		}
	}
	affected, err := s.Store.Auths().RevokeSession(ctx, raw)
	if err != nil {
		return apiErr("登出失败（会话吊销内部错误）"), http.StatusInternalServerError
	}
	if affected == 0 {
		// 0 行 = 会话不存在/已撤销/已过期：如实返回 revoked=false，不伪装成功。
		s.log().Warn("argus.auth.logout_not_revoked", "reason", "session_not_found_or_already_revoked")
		return &argus.AuthLogoutResponse{Revoked: false}, http.StatusOK
	}
	return &argus.AuthLogoutResponse{Revoked: true}, http.StatusOK
}

// tokenRawKey raw bearer 的 ctx 键（logout 用；登录响应 token 不回读）。
var tokenRawKey = ctxscope.NewKey[string]("argus/service.token_raw")

// ContextWithTokenRaw 写入原始 Bearer token（handler 在 logout 前注入）。
func ContextWithTokenRaw(ctx context.Context, raw string) context.Context {
	return ctxscope.With(ctx, tokenRawKey, raw)
}

// TokenRawFromContext 取原始 Bearer token。
func TokenRawFromContext(ctx context.Context) string {
	s, _ := ctxscope.From(ctx, tokenRawKey)
	return s
}

func authMe(s *Service, ctx context.Context) (*argus.AuthMeResponse, int) {
	username, role, ok := SessionFromContext(ctx)
	if !ok {
		// 静态 token：投影 scope 而非用户名。
		scope := ScopeFromContext(ctx)
		if scope == "" {
			return nil, http.StatusUnauthorized
		}
		return &argus.AuthMeResponse{
			Username: "(static-token)", Role: "token", Scope: scope,
			Permissions: permissionsForScope(scope, "", tenant.FromContext(ctx) == tenant.Default),
		}, http.StatusOK
	}
	// user_id 回填（IDL optional 字段此前从未接线——控制台「我的权限」恒显
	// 「—」）。best-effort：静态 token/用户行缺失（如仅 bootstrap 会话）留空。
	var userID string
	if u, err := s.Store.Auths().GetUserByUsername(ctx, username); err == nil {
		userID = u.ID
	}
	return &argus.AuthMeResponse{
		Username: username, Role: role, Scope: storage.RoleToScope(role),
		Permissions: permissionsForScope(storage.RoleToScope(role), role, tenant.FromContext(ctx) == tenant.Default),
		UserID:      &userID,
	}, http.StatusOK
}

// canDecide 业务裁定面（审批票 / 合并 / 受控推送）。
// 平台管理与业务裁定**物理分离**（MergePilot 同款）：
//   - 会话 role=maintainer → 可裁定，不可管理
//   - 会话 role=admin     → 可管理，**不可裁定**（platform_admin 刻意无 merge）
//   - 静态 token（无会话）admin 档 → 部署超管，两面皆可（冷启动/运维）
func canDecide(ctx context.Context) bool {
	if ScopeFromContext(ctx) != "admin" {
		return false
	}
	_, role, ok := SessionFromContext(ctx)
	if !ok {
		return true // 静态 token = 部署超管
	}
	return role == storage.RoleMaintainer
}

// canManage 租户内成员/配置管理面（邀请与成员管理）：
// 会话 role=admin 或静态 token admin 档（部署超管）。
func canManage(ctx context.Context) bool {
	if ScopeFromContext(ctx) != "admin" {
		return false
	}
	_, role, ok := SessionFromContext(ctx)
	if !ok {
		return true
	}
	return role == storage.RoleAdmin
}

// canManageInstance 实例级全局主权（共享平台账户 / 跨租户准入矩阵）：
// 除具备 admin 管理权外，必须位于 default 租户，严防非 default 子租户 admin 越权篡改全实例共享凭据。
func canManageInstance(ctx context.Context) bool {
	return canManage(ctx) && tenant.FromContext(ctx) == tenant.Default
}

// canReadAudit 审计日志查询与导出权：
// 允许本租户 admin、部署超管（admin 档静态 token）以及 auditor 审计角色；
// viewer/operator/maintainer 均不可读审计日志。
func canReadAudit(ctx context.Context) bool {
	if canManage(ctx) {
		return true
	}
	_, role, ok := SessionFromContext(ctx)
	return ok && role == storage.RoleAuditor
}

// permissionsForScope my_permissions 投影（MergePilot 同名能力对齐）。
// 会话角色非递增：maintainer 与 admin 分属裁定面/管理面，互不包含；
// 非 default 租户的 admin 无全局 ManageInstance 权，auditor 显式获得 ReadAudit。
func permissionsForScope(scope, role string, isDefaultTenant bool) *argus.AuthPermissions {
	isAdmin := scope == "admin"
	isCI := isAdmin || scope == "ci"
	isRead := isCI || scope == "read"
	p := &argus.AuthPermissions{
		ReadRepository: isRead,
		RequestReview:  isCI,
	}
	switch {
	case role == storage.RoleMaintainer:
		// 业务裁定面：审批/合并/推送；无管理、无审计读。
		p.DecideReview, p.ApplyFix, p.MergePr = true, true, true
	case role == storage.RoleAdmin:
		// 平台管理面：成员/审计；实例全局主权仅限 default 租户 admin；刻意无裁定。
		p.ManageMembership = true
		p.ManageInstance = isDefaultTenant
		p.ReadAudit = true
	case role == storage.RoleAuditor:
		// 合规审计面：只读 + 审计查询/导出。
		p.ReadAudit = true
	case role == "":
		// 静态 token（部署超管）：admin 档全开（实例主权同样受 default 租户约束），低档按 scope。
		p.DecideReview, p.ApplyFix, p.MergePr = isAdmin, isAdmin, isAdmin
		p.ReadAudit = isAdmin
		p.ManageMembership = isAdmin
		p.ManageInstance = isAdmin && isDefaultTenant
	default:
		// viewer / operator / 未知：只读或 ci，无裁定无管理无审计。
	}
	return p
}

func authInvite(s *Service, ctx context.Context, req *argus.AuthInviteRequest) (any, int) {
	// 平台管理面：会话 admin 角色或部署超管；maintainer 不可邀请（物理分离）。
	if !canManage(ctx) {
		return apiErr("需要管理权（manage_membership）——邀请仅限 admin 角色或部署超管 token"), http.StatusForbidden
	}
	role := strings.TrimSpace(req.GetRole())
	if role == "" || !storage.ValidRole(role) || role == storage.RoleAdmin {
		// 邀请永不授予 admin。
		return apiErr("role 只支持 viewer|operator|maintainer|auditor（admin 不能通过邀请授予）"), http.StatusBadRequest
	}
	ttl := inviteTTL
	if req.TTLHours != nil && *req.TTLHours > 0 {
		ttl = time.Duration(*req.TTLHours) * time.Hour
	}
	createdBy, _, _ := SessionFromContext(ctx)
	if createdBy == "" {
		createdBy = "static-admin"
	}
	token, inv, err := s.Store.Auths().CreateInvite(ctx, role, optionalAuthString(req.Username), createdBy, ttl)
	if err != nil {
		s.log().Warn("argus.auth.invite_failed", "error", err.Error())
		return apiErr("创建邀请失败（内部错误）"), http.StatusInternalServerError
	}
	if s.Audit != nil {
		s.audit(ctx, "auth.invite_created", "invite_id", inv.ID, "role", role, "by", createdBy)
	}
	return &argus.AuthInviteResponse{
		InviteID: inv.ID, Token: token, Role: role, ExpiresAt: inv.ExpiresAt.Unix(),
	}, http.StatusOK
}

func authAcceptInvite(s *Service, ctx context.Context, req *argus.AuthAcceptInviteRequest) (any, int) {
	if req.GetToken() == "" || req.GetUsername() == "" || req.GetPassword() == "" {
		return apiErr("token/username/password 不能为空"), http.StatusBadRequest
	}
	u, err := s.Store.Auths().AcceptInvite(ctx, req.GetToken(), req.GetUsername(), req.GetPassword())
	if err != nil {
		return apiErr("邀请码无效或已过期，或用户名/密码不符合要求"), http.StatusUnauthorized
	}
	if s.Audit != nil {
		s.audit(ctx, "auth.invite_accepted", "username", u.Username, "role", u.Role)
	}
	return &argus.AuthAcceptInviteResponse{
		Username: u.Username, Role: u.Role, Created: true,
	}, http.StatusOK
}

func optionalAuthString(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
