// platform_account_instance.go —— platform_accounts 实例级收敛迁移
// （v9.7.0，一次性，marker=platform_accounts_instance_v1）。
//
// 背景：v8.11.0 建表时 tenant_id 入主键，但运行时 cfg.Platforms 是全局单例，
// 按租户分区只造成"bootstrap 只加载 default + 任租户 admin 写入改全局"的
// 错配。v9.7.0 起账户语义定为实例级：canonical 行恒为 tenant_id='default'。
//
// 本迁移只做"补 default 行 + 单默认"，**不删除任何历史行**（回滚安全：旧
// 二进制仍能看到自己租户的行；新二进制只读 default 行）。历史非 default
// 行在 v8.11.0 运行时本来就没被加载过，保留零副作用。

package storage

import (
	"context"
	"sort"
	"time"

	"gorm.io/gorm/clause"

	"github.com/yi-nology/argus/internal/tenant"
)

// platformAccountLegacy 迁移读面：带 tenant_id 的旧行形态。
type platformAccountLegacy struct {
	TenantID       string     `gorm:"column:tenant_id"`
	Key            string     `gorm:"column:key"`
	Name           string     `gorm:"column:name"`
	Type           string     `gorm:"column:type"`
	BaseURL        string     `gorm:"column:base_url"`
	Token          string     `gorm:"column:token"`
	WriteToken     string     `gorm:"column:write_token"`
	Secret         string     `gorm:"column:secret"`
	TokenStyle     string     `gorm:"column:token_style"`
	SkipTLS        bool       `gorm:"column:skip_tls"`
	IsDefault      bool       `gorm:"column:is_default"`
	LastTestAt     *time.Time `gorm:"column:last_test_at"`
	LastTestResult string     `gorm:"column:last_test_result"`
	UpdatedBy      string     `gorm:"column:updated_by"`
	UpdatedAt      time.Time  `gorm:"column:updated_at"`
}

func (platformAccountLegacy) TableName() string { return "platform_accounts" }

// migratePlatformAccountsInstance 一次性收敛（见文件头注释）。
func (s *Store) migratePlatformAccountsInstance(ctx context.Context) (int, error) {
	return migratePlatformAccountsInstance(s, ctx)
}

func migratePlatformAccountsInstance(s *Store, ctx context.Context) (int, error) {
	ctx = tenant.WithoutScope(ctx)
	var all []platformAccountLegacy
	if err := s.db.WithContext(ctx).
		Order(clause.OrderByColumn{Column: clause.Column{Name: "key"}}).
		Order(clause.OrderByColumn{Column: clause.Column{Name: "updated_at"}, Desc: true}).
		Find(&all).Error; err != nil {
		return 0, err
	}
	byKey := map[string][]platformAccountLegacy{}
	keys := make([]string, 0, len(all))
	for _, row := range all {
		if row.Key == "" {
			continue // 历史脏行：无 key 无法成为 canonical，保留不动
		}
		if _, ok := byKey[row.Key]; !ok {
			keys = append(keys, row.Key)
		}
		byKey[row.Key] = append(byKey[row.Key], row)
	}
	sort.Strings(keys)

	touched := 0
	for _, key := range keys {
		rows := byKey[key]
		var def *platformAccountLegacy
		for i := range rows {
			// 只认字面 default：空/空白 tenant_id 属历史脏行，按非 default 处理
			// （下面会复制一条 canonical default 行，脏行保留不动）。
			if rows[i].TenantID == platformAccountDefaultTenant {
				def = &rows[i]
				break
			}
		}
		// 该 key 是否存在"默认平台"意图（任一旧行 is_default），以及最近设置时刻。
		wantDefault := false
		var latest time.Time
		for _, row := range rows {
			if row.IsDefault {
				wantDefault = true
				if row.UpdatedAt.After(latest) {
					latest = row.UpdatedAt
				}
			}
		}
		if def == nil {
			best := rows[0]
			for _, row := range rows {
				if row.IsDefault && !best.IsDefault {
					best = row
				}
			}
			copyRow := &PlatformAccount{
				TenantID: platformAccountDefaultTenant,
				Key:      best.Key, Name: best.Name, Type: best.Type,
				BaseURL: best.BaseURL, Token: best.Token, WriteToken: best.WriteToken,
				Secret: best.Secret, TokenStyle: best.TokenStyle, SkipTLS: best.SkipTLS,
				IsDefault: best.IsDefault, LastTestAt: best.LastTestAt,
				LastTestResult: best.LastTestResult, UpdatedBy: best.UpdatedBy,
				UpdatedAt: best.UpdatedAt,
			}
			res := s.db.WithContext(ctx).
				Clauses(clause.OnConflict{DoNothing: true}).Create(copyRow)
			if res.Error != nil {
				return touched, res.Error
			}
			if res.RowsAffected > 0 {
				touched++
			}
			continue
		}
		if wantDefault && !def.IsDefault {
			sets := map[string]any{"is_default": true}
			if latest.After(def.UpdatedAt) {
				sets["updated_at"] = latest
			}
			res := s.db.WithContext(ctx).Model(&PlatformAccount{}).
				Where(&PlatformAccount{TenantID: platformAccountDefaultTenant, Key: key}).
				Updates(sets)
			if res.Error != nil {
				return touched, res.Error
			}
			touched += int(res.RowsAffected)
		}
	}

	// 单默认不变式：多 key 同时 is_default 时保留最近设置的一条（updated_at 最新，
	// 同刻按 key 字典序），其余清除。
	var defaults []PlatformAccount
	if err := s.db.WithContext(ctx).
		Where("tenant_id = ? AND is_default = ?", platformAccountDefaultTenant, true).
		Order(clause.OrderByColumn{Column: clause.Column{Name: "updated_at"}, Desc: true}).
		Order(clause.OrderByColumn{Column: clause.Column{Name: "key"}}).
		Find(&defaults).Error; err != nil {
		return touched, err
	}
	if len(defaults) > 1 {
		keep := defaults[0].Key
		res := s.db.WithContext(ctx).Model(&PlatformAccount{}).
			Where(&PlatformAccount{TenantID: platformAccountDefaultTenant, IsDefault: true}).
			Where(clause.Neq{Column: clause.Column{Name: "key"}, Value: keep}).
			Update("is_default", false)
		if res.Error != nil {
			return touched, res.Error
		}
		touched += int(res.RowsAffected)
	}
	return touched, nil
}
