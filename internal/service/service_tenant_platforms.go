// service_tenant_platforms.go —— 租户平台准入矩阵（v9.7.0，/settings/tenants）。
//
// 语义：平台凭据是实例级（/settings/platforms）；本面只管理"哪个租户能用哪个
// 已装配平台"。判定优先级见 service_platform_access.go：
// profile 强制启用 > 显式开关 > 基线快照（已装配默认开、新平台默认关）。
//
// 授权：全部 canManage（实例 admin；与 /platforms、/auth/invites 同门）。

package service

import (
	"context"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/yi-nology/argus/internal/config"
	"github.com/yi-nology/argus/internal/storage"
	"github.com/yi-nology/argus/internal/tenant"
)

// TenantPlatformInfo 租户行（矩阵左列）。
type TenantPlatformInfo struct {
	ID               string   `json:"id"`
	Profile          bool     `json:"profile"`
	ProfilePlatforms []string `json:"profile_platforms,omitempty"`
}

// TenantPlatformCell 租户 × 平台有效值。
type TenantPlatformCell struct {
	Enabled  bool `json:"enabled"`
	Explicit bool `json:"explicit"` // true=显式开关；false=基线/profile
	Forced   bool `json:"forced"`   // true=profile 强制启用（开关不可改）
}

// ListKnownTenants GET /console/tenants：租户 ID 全集（矩阵行来源）。
func (s *Service) ListKnownTenants(ctx context.Context) (map[string]any, int) {
	return listKnownTenants(s, ctx)
}

func listKnownTenants(s *Service, ctx context.Context) (map[string]any, int) {
	if !canManageInstance(ctx) {
		return map[string]any{"error": "仅实例管理员（default 租户 admin）可查看租户清单"}, http.StatusForbidden
	}
	if s.Store == nil {
		return nil, http.StatusServiceUnavailable
	}
	ids, err := knownTenantIDs(s, ctx)
	if err != nil {
		s.log().Warn("argus.tenants.list_failed", "error", err.Error())
		return map[string]any{"error": "租户清单读取失败"}, http.StatusInternalServerError
	}
	out := make([]TenantPlatformInfo, 0, len(ids))
	for _, id := range ids {
		profPlatforms := s.ProfilePlatforms(id)
		out = append(out, TenantPlatformInfo{
			ID: id, Profile: len(profPlatforms) > 0, ProfilePlatforms: profPlatforms,
		})
	}
	return map[string]any{"tenants": out, "total": len(out)}, http.StatusOK
}

// TenantPlatformMatrix GET /console/tenant-platforms：平台 × 租户矩阵。
func (s *Service) TenantPlatformMatrix(ctx context.Context) (map[string]any, int) {
	return tenantPlatformMatrix(s, ctx)
}

func tenantPlatformMatrix(s *Service, ctx context.Context) (map[string]any, int) {
	if !canManageInstance(ctx) {
		return map[string]any{"error": "仅实例管理员（default 租户 admin）可查看租户平台矩阵"}, http.StatusForbidden
	}
	if s.Store == nil {
		return nil, http.StatusServiceUnavailable
	}
	platforms := deployedPlatformNames(s)
	ids, err := knownTenantIDs(s, ctx)
	if err != nil {
		s.log().Warn("argus.tenants.matrix_ids_failed", "error", err.Error())
		return map[string]any{"error": "租户清单读取失败"}, http.StatusInternalServerError
	}
	rows, err := s.Store.ListAllTenantPlatformOverrides(ctx)
	if err != nil {
		s.log().Warn("argus.tenants.matrix_overrides_failed", "error", err.Error())
		return map[string]any{"error": "租户平台开关读取失败"}, http.StatusInternalServerError
	}
	baseline, captured, err := s.Store.GetPlatformBaseline(ctx)
	if err != nil {
		s.log().Warn("argus.tenants.matrix_baseline_failed", "error", err.Error())
		return map[string]any{"error": "平台启用基线读取失败"}, http.StatusInternalServerError
	}
	overrides := map[string]map[string]bool{} // tenant -> platform -> enabled
	for _, r := range rows {
		tid := tenant.Normalize(r.TenantID)
		if overrides[tid] == nil {
			overrides[tid] = map[string]bool{}
		}
		overrides[tid][strings.ToLower(r.Platform)] = r.Enabled
	}

	tenantsOut := make([]map[string]any, 0, len(ids))
	for _, id := range ids {
		profPlatforms := s.ProfilePlatforms(id)
		forced := make(map[string]bool, len(profPlatforms))
		for _, p := range profPlatforms {
			forced[p] = true
		}
		cells := make(map[string]TenantPlatformCell, len(platforms))
		for _, p := range platforms {
			cell := TenantPlatformCell{Enabled: baseline[p]}
			if !captured {
				cell.Enabled = true // 基线未捕获（测试/未走 main 装配）：旧可用性语义
			}
			if forced[p] {
				cell.Enabled, cell.Forced = true, true
			} else if v, ok := overrides[id][p]; ok {
				cell.Enabled, cell.Explicit = v, true
			}
			cells[p] = cell
		}
		tenantsOut = append(tenantsOut, map[string]any{
			"id":                id,
			"profile_platforms": profPlatforms,
			"cells":             cells,
		})
	}
	baseKeys := make([]string, 0, len(baseline))
	for p := range baseline {
		baseKeys = append(baseKeys, p)
	}
	sort.Strings(baseKeys)
	return map[string]any{
		"platforms":         platforms,
		"baseline":          baseKeys,
		"baseline_captured": captured,
		"tenants":           tenantsOut,
	}, http.StatusOK
}

// deployedPlatformNames 实例级已装配平台（矩阵列；不看租户准入——准入值由
// cells 表达）。profile 是"已装配平台的租户级凭据覆盖"，不单独扩展装配面。
func deployedPlatformNames(s *Service) []string {
	out := make([]string, 0, len(config.SupportedPlatforms))
	for _, name := range config.SupportedPlatforms {
		if _, _, ok := s.requirePlatform(name); ok {
			out = append(out, name)
		}
	}
	return out
}

// SetTenantPlatform PUT /console/tenant-platforms/:tenant/:platform：写显式开关。
func (s *Service) SetTenantPlatform(ctx context.Context, tenantID, platform string, enabled bool) (map[string]any, int) {
	return setTenantPlatform(s, ctx, tenantID, platform, enabled)
}

func setTenantPlatform(s *Service, ctx context.Context, tenantID, platform string, enabled bool) (map[string]any, int) {
	if !canManageInstance(ctx) {
		return map[string]any{"error": "仅实例管理员（default 租户 admin）可管理租户平台开关"}, http.StatusForbidden
	}
	if s.Store == nil {
		return nil, http.StatusServiceUnavailable
	}
	tid := strings.TrimSpace(tenantID)
	if config.NormalizeTenantID(tid) == "" {
		return map[string]any{"error": "租户 ID 非法（空/含空白/路径分隔符）"}, http.StatusBadRequest
	}
	platform = strings.ToLower(strings.TrimSpace(platform))
	if !platformKeyValid(platform) {
		return map[string]any{"error": "未知平台：" + platform}, http.StatusBadRequest
	}
	row := &storage.TenantPlatformOverride{
		TenantID: tid, Platform: platform, Enabled: enabled,
		UpdatedBy: TokenFPFromContext(ctx), UpdatedAt: time.Now(),
	}
	if err := s.Store.UpsertTenantPlatformOverride(ctx, row); err != nil {
		s.log().Warn("argus.tenants.override_write_failed", "tenant", tid,
			"platform", platform, "error", err.Error())
		return map[string]any{"error": "租户平台开关写入失败"}, http.StatusInternalServerError
	}
	s.audit(ctx, "tenant.platform.toggle", "tenant", tid, "platform", platform, "enabled", enabled)
	return map[string]any{"tenant": tid, "platform": platform, "enabled": enabled}, http.StatusOK
}

// ResetTenantPlatform DELETE /console/tenant-platforms/:tenant/:platform：
// 删除显式开关，恢复基线/profile 默认。
func (s *Service) ResetTenantPlatform(ctx context.Context, tenantID, platform string) (map[string]any, int) {
	return resetTenantPlatform(s, ctx, tenantID, platform)
}

// knownTenantIDs 矩阵行全集：存储聚合 ∪ ARGUS_TENANT_PROFILES 的租户键
// （profile-only 租户没有业务行，但同样需要配置开关）。
func knownTenantIDs(s *Service, ctx context.Context) ([]string, error) {
	ids, err := s.Store.ListKnownTenantIDs(ctx)
	if err != nil {
		return nil, err
	}
	var profiles map[string]config.TenantProfile
	if s.Cfg != nil {
		profiles = s.Cfg.TenantProfiles
	}
	seen := make(map[string]bool, len(ids)+len(profiles))
	out := make([]string, 0, len(ids)+len(profiles))
	for _, id := range ids {
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	for id := range profiles {
		norm := tenant.Normalize(id)
		if norm != "" && !seen[norm] {
			seen[norm] = true
			out = append(out, norm)
		}
	}
	sort.Strings(out)
	return out, nil
}

func resetTenantPlatform(s *Service, ctx context.Context, tenantID, platform string) (map[string]any, int) {
	if !canManageInstance(ctx) {
		return map[string]any{"error": "仅实例管理员（default 租户 admin）可管理租户平台开关"}, http.StatusForbidden
	}
	if s.Store == nil {
		return nil, http.StatusServiceUnavailable
	}
	tid := strings.TrimSpace(tenantID)
	if config.NormalizeTenantID(tid) == "" {
		return map[string]any{"error": "租户 ID 非法（空/含空白/路径分隔符）"}, http.StatusBadRequest
	}
	platform = strings.ToLower(strings.TrimSpace(platform))
	if !platformKeyValid(platform) {
		return map[string]any{"error": "未知平台：" + platform}, http.StatusBadRequest
	}
	deleted, err := s.Store.DeleteTenantPlatformOverride(ctx, tid, platform)
	if err != nil {
		s.log().Warn("argus.tenants.override_delete_failed", "tenant", tid,
			"platform", platform, "error", err.Error())
		return map[string]any{"error": "租户平台开关删除失败"}, http.StatusInternalServerError
	}
	s.audit(ctx, "tenant.platform.reset", "tenant", tid, "platform", platform, "deleted", deleted)
	return map[string]any{"tenant": tid, "platform": platform, "deleted": deleted}, http.StatusOK
}
