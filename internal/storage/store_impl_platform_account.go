// store_impl_platform_account.go —— Store 方法体的包级实现（转发壳见原文件）。
// 先查后写事务式 upsert（与 prints/reposettings 同纪律，SQLite/MySQL 双方言稳）。
//
// v9.7.0 实例级语义：canonical 行恒为 tenant_id='default'，所有读写显式带
// 该谓词并 tenant.WithoutScope（历史其它租户行保留但不生效；回滚安全）。
// 禁止再依赖请求 ctx 的租户切分——运行时 cfg.Platforms 是全局单例。

package storage

import (
	"context"
	"errors"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/yi-nology/argus/internal/tenant"
)

// platformAccountDefaultTenant 实例账户的固定命名空间（与 tenant.Default 同字面量；
// 本包刻意用常量表达"实例级"而非"当前租户"，防误改回请求租户）。
const platformAccountDefaultTenant = "default"

// getPlatformAccount 的包级实现（转发壳见原文件）。
func getPlatformAccount(s *Store, ctx context.Context, key string) (*PlatformAccount, error) {
	if key == "" {
		return nil, errors.New("storage: GetPlatformAccount 缺 key")
	}
	ctx = tenant.WithoutScope(ctx)
	var row PlatformAccount
	err := s.db.WithContext(ctx).
		Where(&PlatformAccount{TenantID: platformAccountDefaultTenant, Key: key}).
		First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if err := decryptPlatformSecrets(s, &row); err != nil {
		return nil, err
	}
	return &row, nil
}

// upsertPlatformAccount 的包级实现（转发壳见原文件）。
// Token/WriteToken/Secret 空串 = 保持原值（写入面「留空不变」语义的存储侧兑现）；
// 落库前经 secretBox 透明加密（不篡改调用方入参明文字段，供运行时装配消费）。
// IsDefault=true 时同事务清掉其它 default 行的 is_default（单默认不变式）。
func upsertPlatformAccount(s *Store, ctx context.Context, row *PlatformAccount) error {
	if row == nil || row.Key == "" {
		return errors.New("storage: UpsertPlatformAccount 缺 key")
	}
	ctx = tenant.WithoutScope(ctx)
	row.TenantID = platformAccountDefaultTenant
	encRow, err := encryptPlatformSecrets(s, row)
	if err != nil {
		return err
	}
	return s.withWrite(func() error {
		return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			var cur PlatformAccount
			err := tx.Where(&PlatformAccount{TenantID: platformAccountDefaultTenant, Key: encRow.Key}).
				First(&cur).Error
			if errors.Is(err, gorm.ErrRecordNotFound) {
				if encRow.IsDefault {
					if err := clearOtherPlatformDefaults(tx, encRow.Key); err != nil {
						return err
					}
				}
				return tx.Create(encRow).Error
			}
			if err != nil {
				return err
			}
			if encRow.IsDefault {
				if err := clearOtherPlatformDefaults(tx, encRow.Key); err != nil {
					return err
				}
			}
			// 凭据三件套：非空才覆盖（空=调用方要求保持原值）。
			sets := map[string]any{
				"name": encRow.Name, "type": encRow.Type, "base_url": encRow.BaseURL,
				"token_style": encRow.TokenStyle, "skip_tls": encRow.SkipTLS,
				"is_default": encRow.IsDefault, "updated_by": encRow.UpdatedBy,
				"updated_at": encRow.UpdatedAt,
			}
			if encRow.Token != "" {
				sets["token"] = encRow.Token
			}
			if encRow.WriteToken != "" {
				sets["write_token"] = encRow.WriteToken
			}
			if encRow.Secret != "" {
				sets["secret"] = encRow.Secret
			}
			return tx.Model(&cur).Updates(sets).Error
		})
	})
}

// clearOtherPlatformDefaults 单默认不变式：清掉除 key 外的 default 行标记。
func clearOtherPlatformDefaults(tx *gorm.DB, key string) error {
	return tx.Model(&PlatformAccount{}).
		Where(&PlatformAccount{TenantID: platformAccountDefaultTenant, IsDefault: true}).
		Where(clause.Neq{Column: clause.Column{Name: "key"}, Value: key}).
		Update("is_default", false).Error
}

// deletePlatformAccount 的包级实现（转发壳见原文件）。
func deletePlatformAccount(s *Store, ctx context.Context, key string) (bool, error) {
	if key == "" {
		return false, errors.New("storage: DeletePlatformAccount 缺 key")
	}
	ctx = tenant.WithoutScope(ctx)
	var deleted bool
	err := s.withWrite(func() error {
		res := s.db.WithContext(ctx).
			Where(&PlatformAccount{TenantID: platformAccountDefaultTenant, Key: key}).
			Delete(&PlatformAccount{})
		deleted = res.RowsAffected > 0
		return res.Error
	})
	return deleted, err
}

// listPlatformAccounts 的包级实现（转发壳见原文件）。
func listPlatformAccounts(s *Store, ctx context.Context) ([]*PlatformAccount, error) {
	ctx = tenant.WithoutScope(ctx)
	var rows []*PlatformAccount
	err := s.db.WithContext(ctx).
		Where("tenant_id = ?", platformAccountDefaultTenant).
		Order(clause.OrderByColumn{Column: clause.Column{Name: "key"}}).
		Find(&rows).Error
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		if derr := decryptPlatformSecrets(s, r); derr != nil {
			return nil, derr
		}
	}
	return rows, nil
}

// updatePlatformAccountTest 的包级实现（转发壳见原文件）。
func updatePlatformAccountTest(s *Store, ctx context.Context, key, result string) error {
	if key == "" {
		return errors.New("storage: UpdatePlatformAccountTest 缺 key")
	}
	ctx = tenant.WithoutScope(ctx)
	return s.withWrite(func() error {
		return s.db.WithContext(ctx).Model(&PlatformAccount{}).
			Where(&PlatformAccount{TenantID: platformAccountDefaultTenant, Key: key}).
			Updates(map[string]any{
				"last_test_result": result,
				"last_test_at":     time.Now(),
			}).Error
	})
}
