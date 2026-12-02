// tenant_platform.go —— 租户平台准入存储（v9.7.0）。
//
// 两张表：
//   - tenant_platform_overrides：租户 × 平台显式开关（缺行 = 走基线默认）；
//   - platform_enable_baseline：实例级单行快照（升级/首启时刻"已装配"平台
//     集合）——已装配默认开、之后新增平台默认关。
//
// 语义：平台账户是实例级（platform_accounts canonical 行恒 tenant_id=default），
// 租户差异只体现在准入开关；凭据差异仍走 ARGUS_TENANT_PROFILES（profile 出现
// 即强制启用，不受本表约束）。

package storage

import (
	"context"
	"time"
)

// TenantPlatformOverride 租户平台显式开关（PK=tenant_id+platform_key）。
type TenantPlatformOverride struct {
	TenantID string `gorm:"column:tenant_id;size:64;not null;default:default;primaryKey"`
	Platform string `gorm:"column:platform_key;size:32;not null;primaryKey"`
	Enabled  bool   `gorm:"column:enabled;not null"`
	// UpdatedBy 写入者 token 指纹（TokenFPFromContext，sha256 前 8 hex）。
	UpdatedBy string    `gorm:"column:updated_by;size:64"`
	UpdatedAt time.Time `gorm:"column:updated_at"`
}

func (TenantPlatformOverride) TableName() string { return "tenant_platform_overrides" }

// PlatformEnableBaseline 实例级启用基线（单行，id 恒为 1）。
// PlatformsJSON 是平台键 JSON 数组快照；captured_at 非空即已捕获（含空集）。
type PlatformEnableBaseline struct {
	ID            int       `gorm:"column:id;primaryKey"`
	PlatformsJSON string    `gorm:"column:platforms_json;type:text;not null"`
	CapturedAt    time.Time `gorm:"column:captured_at"`
}

func (PlatformEnableBaseline) TableName() string { return "platform_enable_baseline" }

// GetTenantPlatformOverride 当前 ctx 租户的显式开关；无行返回 (nil, nil)。
func (s *Store) GetTenantPlatformOverride(ctx context.Context, platform string) (*TenantPlatformOverride, error) {
	return getTenantPlatformOverride(s, ctx, platform)
}

// GetTenantPlatformOverrideFor 指定租户的显式开关（admin 矩阵面）。
func (s *Store) GetTenantPlatformOverrideFor(ctx context.Context, tenantID, platform string) (*TenantPlatformOverride, error) {
	return getTenantPlatformOverrideFor(s, ctx, tenantID, platform)
}

// ListTenantPlatformOverrides 当前 ctx 租户的全部显式开关。
func (s *Store) ListTenantPlatformOverrides(ctx context.Context) ([]*TenantPlatformOverride, error) {
	return listTenantPlatformOverrides(s, ctx)
}

// ListAllTenantPlatformOverrides 全租户显式开关（admin 矩阵面，跨租户读）。
func (s *Store) ListAllTenantPlatformOverrides(ctx context.Context) ([]*TenantPlatformOverride, error) {
	return listAllTenantPlatformOverrides(s, ctx)
}

// UpsertTenantPlatformOverride 写入显式开关（显式 tenant_id；admin 可代租户写）。
func (s *Store) UpsertTenantPlatformOverride(ctx context.Context, row *TenantPlatformOverride) error {
	return upsertTenantPlatformOverride(s, ctx, row)
}

// DeleteTenantPlatformOverride 删除显式开关（恢复基线默认）；返回是否确有删除。
func (s *Store) DeleteTenantPlatformOverride(ctx context.Context, tenantID, platform string) (bool, error) {
	return deleteTenantPlatformOverride(s, ctx, tenantID, platform)
}

// ListKnownTenantIDs 已知租户 ID 全集（admin 矩阵面的行来源）：users / sessions /
// tenant_repos / tasks / tenant_platform_overrides / platform_accounts 的
// DISTINCT tenant_id，跨租户读取（tenant.WithoutScope）。
func (s *Store) ListKnownTenantIDs(ctx context.Context) ([]string, error) {
	return listKnownTenantIDs(s, ctx)
}

// GetPlatformBaseline 启用基线快照；captured=false 表示尚未捕获（首次启动前）。
func (s *Store) GetPlatformBaseline(ctx context.Context) (platforms map[string]bool, captured bool, err error) {
	return getPlatformBaseline(s, ctx)
}

// CapturePlatformBaselineIfAbsent 首次启动幂等捕获基线（已存在则 no-op）。
// 返回 captured=true 表示本次写入生效（调用方打日志）。
func (s *Store) CapturePlatformBaselineIfAbsent(ctx context.Context, platforms []string) (bool, error) {
	return capturePlatformBaselineIfAbsent(s, ctx, platforms)
}
