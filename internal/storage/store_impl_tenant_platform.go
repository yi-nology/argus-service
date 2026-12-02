// store_impl_tenant_platform.go —— 租户平台准入存储的包级实现（转发壳见
// tenant_platform.go）。跨租户形态一律 tenant.WithoutScope + 显式 tenant_id，
// 与 platform_accounts 实例级语义同纪律。

package storage

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/yi-nology/argus/internal/tenant"
)

func getTenantPlatformOverride(s *Store, ctx context.Context, platform string) (*TenantPlatformOverride, error) {
	return getTenantPlatformOverrideFor(s, ctx, tenant.FromContext(ctx), platform)
}

func getTenantPlatformOverrideFor(s *Store, ctx context.Context, tenantID, platform string) (*TenantPlatformOverride, error) {
	if platform == "" {
		return nil, errors.New("storage: GetTenantPlatformOverride 缺 platform")
	}
	tenantID = normalizeTenantNamespace(tenantID)
	ctx = tenant.WithoutScope(ctx)
	var row TenantPlatformOverride
	err := s.db.WithContext(ctx).
		Where("tenant_id = ? AND platform_key = ?", tenantID, platform).
		First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &row, nil
}

func listTenantPlatformOverrides(s *Store, ctx context.Context) ([]*TenantPlatformOverride, error) {
	tenantID := tenant.FromContext(ctx)
	ctx = tenant.WithoutScope(ctx)
	var rows []*TenantPlatformOverride
	err := s.db.WithContext(ctx).
		Where("tenant_id = ?", tenantID).
		Order("platform_key ASC").Find(&rows).Error
	return rows, err
}

func listAllTenantPlatformOverrides(s *Store, ctx context.Context) ([]*TenantPlatformOverride, error) {
	ctx = tenant.WithoutScope(ctx)
	var rows []*TenantPlatformOverride
	err := s.db.WithContext(ctx).
		Order("tenant_id ASC, platform_key ASC").Find(&rows).Error
	return rows, err
}

func upsertTenantPlatformOverride(s *Store, ctx context.Context, row *TenantPlatformOverride) error {
	if row == nil || row.Platform == "" {
		return errors.New("storage: UpsertTenantPlatformOverride 缺 platform")
	}
	row.TenantID = normalizeTenantNamespace(row.TenantID)
	ctx = tenant.WithoutScope(ctx)
	return s.withWrite(func() error {
		return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			var cur TenantPlatformOverride
			err := tx.Where("tenant_id = ? AND platform_key = ?", row.TenantID, row.Platform).
				First(&cur).Error
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return tx.Create(row).Error
			}
			if err != nil {
				return err
			}
			return tx.Model(&cur).Updates(map[string]any{
				"enabled":    row.Enabled,
				"updated_by": row.UpdatedBy,
				"updated_at": row.UpdatedAt,
			}).Error
		})
	})
}

func deleteTenantPlatformOverride(s *Store, ctx context.Context, tenantID, platform string) (bool, error) {
	if platform == "" {
		return false, errors.New("storage: DeleteTenantPlatformOverride 缺 platform")
	}
	tenantID = normalizeTenantNamespace(tenantID)
	ctx = tenant.WithoutScope(ctx)
	var deleted bool
	err := s.withWrite(func() error {
		res := s.db.WithContext(ctx).
			Where("tenant_id = ? AND platform_key = ?", tenantID, platform).
			Delete(&TenantPlatformOverride{})
		deleted = res.RowsAffected > 0
		return res.Error
	})
	return deleted, err
}

// tenantIDTables 租户 ID 的来源表（admin 矩阵行来源）。platform_accounts 刻意
// 不入列：v9.7.0 起实例级，历史租户行不生效也不应让已退订租户长期出现在矩阵。
var tenantIDTables = []string{
	"users", "sessions", "tenant_repos", "tasks",
	"tenant_platform_overrides",
}

func listKnownTenantIDs(s *Store, ctx context.Context) ([]string, error) {
	ctx = tenant.WithoutScope(ctx)
	seen := map[string]bool{tenant.Default: true}
	out := make([]string, 0, 8)
	out = append(out, tenant.Default) // default 恒为已知租户（零行部署也要可配）
	add := func(ids []string) {
		for _, id := range ids {
			if id = tenant.Normalize(id); id == "" {
				continue
			}
			if !seen[id] {
				seen[id] = true
				out = append(out, id)
			}
		}
	}
	for _, table := range tenantIDTables {
		var ids []string
		if err := s.db.WithContext(ctx).Table(table).
			Distinct("tenant_id").Pluck("tenant_id", &ids).Error; err != nil {
			return nil, err
		}
		add(ids)
	}
	sort.Strings(out)
	return out, nil
}

func getPlatformBaseline(s *Store, ctx context.Context) (map[string]bool, bool, error) {
	var row PlatformEnableBaseline
	err := s.db.WithContext(ctx).Where("id = ?", 1).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	platforms := map[string]bool{}
	if row.PlatformsJSON != "" {
		var keys []string
		if uerr := json.Unmarshal([]byte(row.PlatformsJSON), &keys); uerr != nil {
			return nil, false, uerr
		}
		for _, k := range keys {
			platforms[k] = true
		}
	}
	return platforms, true, nil
}

func capturePlatformBaselineIfAbsent(s *Store, ctx context.Context, platforms []string) (bool, error) {
	keys := append([]string(nil), platforms...)
	sort.Strings(keys)
	// 去重（防御调用方重复键）。
	uniq := keys[:0]
	for i, k := range keys {
		if i == 0 || k != keys[i-1] {
			uniq = append(uniq, k)
		}
	}
	raw, err := json.Marshal(uniq)
	if err != nil {
		return false, err
	}
	row := &PlatformEnableBaseline{
		ID: 1, PlatformsJSON: string(raw), CapturedAt: time.Now(),
	}
	captured := false
	err = s.withWrite(func() error {
		res := s.db.WithContext(ctx).
			Clauses(clause.OnConflict{DoNothing: true}).
			Create(row)
		captured = res.RowsAffected > 0
		return res.Error
	})
	return captured, err
}

// normalizeTenantNamespace 租户命名空间归一（空 → default；与上游 tenant.Normalize
// 同语义，本包显式调用避免把「实例级 default」写成请求 ctx 的空值）。
func normalizeTenantNamespace(id string) string {
	return tenant.Normalize(id)
}
