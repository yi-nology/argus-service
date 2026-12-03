// service_platform_access.go —— 租户平台准入判定单点（v9.7.0）。
//
// 判定优先级（与 docs/design/platform-accounts-multitenant-design.md §3 对齐）：
//  1. ARGUS_TENANT_PROFILES 配了该平台凭据 → 强制启用（运维可信面的显式意图）；
//  2. tenant_platform_overrides 显式开关（admin 矩阵页写入）；
//  3. platform_enable_baseline 快照（已装配默认开、之后新增平台默认关）。
//
// 准入消费点：/console/options（下拉与默认平台）、createTaskDirect（API/MCP/
// 评论指令）、webhook 入站、poller 兜底。profile 凭据本身仍由
// argusctx.ProviderFor 优先使用（本判定只决定"能不能用"）。
//
// 方法体收敛为包级函数：Service 方法数受 archcheck 阈值约束（实质方法 ≤25），
// 导出方法只留一行转发壳。

package service

import (
	"context"
	"strings"

	"github.com/yi-nology/argus/internal/config"
	"github.com/yi-nology/argus/internal/tenant"
)

// PlatformAllowedForTenant 当前租户是否允许使用该平台（转发壳）。
func (s *Service) PlatformAllowedForTenant(ctx context.Context, platform string) bool {
	return platformAllowedForTenant(s, ctx, platform)
}

// platformAllowedForTenant 的包级实现（转发壳见原文件）。
func platformAllowedForTenant(s *Service, ctx context.Context, platform string) bool {
	platform = strings.ToLower(strings.TrimSpace(platform))
	if !platformKeyValid(platform) {
		return false
	}
	return platformAccessSet(s, ctx)[platform]
}

// platformAccessSet 当前租户全平台准入集合（单次取 override 列表 + 基线，
// 避免 console/options 逐平台 N+1 查询）。
//
// 存储故障 fail-closed（profile 强制启用项仍放行）；基线未捕获（测试/未走
// main 装配）按旧语义全放行——生产 main 在 HTTP 启动前已 EnsurePlatformBaseline。
func platformAccessSet(s *Service, ctx context.Context) map[string]bool {
	out := make(map[string]bool, len(config.SupportedPlatforms))
	if s.Cfg == nil {
		for _, p := range config.SupportedPlatforms {
			out[p] = true
		}
		return out
	}
	tid := tenant.FromContext(ctx)
	prof := s.Cfg.ProfileFor(tid)

	overrides := map[string]bool{}
	baseline := map[string]bool{}
	captured := false
	storeErr := false
	if s.Store != nil {
		if rows, err := s.Store.ListTenantPlatformOverrides(ctx); err != nil {
			s.log().Warn("argus.platforms.access_overrides_failed", "tenant", tid, "error", err.Error())
			storeErr = true
		} else {
			for _, r := range rows {
				overrides[strings.ToLower(r.Platform)] = r.Enabled
			}
		}
		if !storeErr {
			var err error
			baseline, captured, err = s.Store.GetPlatformBaseline(ctx)
			if err != nil {
				s.log().Warn("argus.platforms.access_baseline_failed", "tenant", tid, "error", err.Error())
				storeErr = true
			}
		}
	}

	for _, p := range config.SupportedPlatforms {
		if profileHasPlatform(prof, p) {
			out[p] = true // profile 显式配置 = 强制启用
			continue
		}
		if storeErr {
			out[p] = false // 授权面故障 fail-closed
			continue
		}
		if v, ok := overrides[p]; ok {
			out[p] = v
			continue
		}
		if !captured {
			out[p] = true // 基线未捕获（测试/未走 main 装配）：保持旧可用性语义
			continue
		}
		out[p] = baseline[p]
	}
	return out
}

// profileHasPlatform profile 是否显式配置了该平台可用凭据（键名大小写不敏感）。
func profileHasPlatform(prof config.TenantProfile, platform string) bool {
	for name, pc := range prof.Platforms {
		if strings.EqualFold(name, platform) && (pc.Token != "" || pc.GitHubAppEnabled()) {
			return true
		}
	}
	return false
}

// ProfilePlatforms 当前租户 profile 显式配置凭据的平台集合（矩阵页标记用；转发壳）。
func (s *Service) ProfilePlatforms(tenantID string) []string {
	return profilePlatforms(s, tenantID)
}

// profilePlatforms 的包级实现（转发壳见原文件）。
func profilePlatforms(s *Service, tenantID string) []string {
	if s.Cfg == nil {
		return nil
	}
	prof := s.Cfg.ProfileFor(tenantID)
	out := make([]string, 0, len(prof.Platforms))
	for name, pc := range prof.Platforms {
		if pc.Token != "" || pc.GitHubAppEnabled() {
			out = append(out, strings.ToLower(name))
		}
	}
	return out
}
