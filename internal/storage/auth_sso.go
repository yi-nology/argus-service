// auth_sso.go —— 企业 SSO 登录一次性状态与换票票据（跨副本共享，多副本部署必需）。
//
// 键（state / sso_code）只存 sha256 哈希；payload 为服务层 JSON（state 存 verifier/nonce/
// redirect，exchange 存一次性登录响应）。消费为单次原子操作（DELETE 即失效），
// 过期行由写入路径顺带清理。
package storage

import (
	"context"
	"errors"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// SSO 一次性状态类型词表。
const (
	SSOKindState    = "sso_state"
	SSOKindExchange = "sso_exchange"
)

// SSOEphemeral SSO 短期一次性状态行（kind + key_hash 复合主键）。
type SSOEphemeral struct {
	Kind      string    `gorm:"column:kind;size:16;primaryKey"`
	KeyHash   string    `gorm:"column:key_hash;size:64;primaryKey"`
	Payload   string    `gorm:"column:payload;type:text;not null"`
	ExpiresAt time.Time `gorm:"column:expires_at;index"`
	CreatedAt time.Time `gorm:"column:created_at"`
}

func (SSOEphemeral) TableName() string { return "sso_ephemerals" }

// PutSSOEphemeral 写入一次性状态（同 key 覆盖）并顺带清理已过期行。
func (s *AuthStore) PutSSOEphemeral(ctx context.Context, kind, key, payload string, ttl time.Duration) error {
	if kind == "" || key == "" {
		return errors.New("storage: sso ephemeral kind/key 不能为空")
	}
	now := time.Now()
	row := SSOEphemeral{
		Kind: kind, KeyHash: HashToken(key), Payload: payload,
		ExpiresAt: now.Add(ttl), CreatedAt: now,
	}
	return s.withWrite(func() error {
		tx := s.db.WithContext(ctx)
		if err := tx.Where("expires_at < ?", now).Delete(&SSOEphemeral{}).Error; err != nil {
			return err
		}
		return tx.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "kind"}, {Name: "key_hash"}},
			DoUpdates: clause.AssignmentColumns([]string{"payload", "expires_at", "created_at"}),
		}).Create(&row).Error
	})
}

// ConsumeSSOEphemeral 原子消费一次性状态：成功返回 payload；不存在/已过期/已消费返回 false。
func (s *AuthStore) ConsumeSSOEphemeral(ctx context.Context, kind, key string) (string, bool, error) {
	if kind == "" || key == "" {
		return "", false, nil
	}
	keyHash := HashToken(key)
	var payload string
	var ok bool
	now := time.Now()
	err := s.withWrite(func() error {
		return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			var row SSOEphemeral
			q := tx.Where("kind = ? AND key_hash = ?", kind, keyHash)
			// SQLite 单连接 + 写门已串行；MySQL/PG 用行锁保证并发消费只成功一次。
			if !s.isSQLite() {
				q = q.Clauses(clause.Locking{Strength: "UPDATE"})
			}
			if err := q.First(&row).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return nil
				}
				return err
			}
			if err := tx.Where("kind = ? AND key_hash = ?", kind, keyHash).Delete(&SSOEphemeral{}).Error; err != nil {
				return err
			}
			if !row.ExpiresAt.After(now) {
				return nil
			}
			payload, ok = row.Payload, true
			return nil
		})
	})
	return payload, ok, err
}

// GetUserBySSOSubject 按 (issuer, subject) 读取已绑定的 SSO 用户；未绑定返回 ErrNotFound。
func (s *AuthStore) GetUserBySSOSubject(ctx context.Context, issuer, subject string) (*User, error) {
	issuer, subject = strings.TrimSpace(issuer), strings.TrimSpace(subject)
	if issuer == "" || subject == "" {
		return nil, ErrNotFound
	}
	var u User
	err := s.db.WithContext(ctx).
		Where("sso_issuer = ? AND sso_subject = ?", issuer, subject).First(&u).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &u, nil
}

// BindSSOSubject 首次绑定 (issuer, subject) 到用户；仅当前未绑定时成功（CAS）。
// 返回 false 表示用户已被其他 SSO 身份绑定（或不存在），调用方须拒绝或复核。
func (s *AuthStore) BindSSOSubject(ctx context.Context, userID, issuer, subject string) (bool, error) {
	issuer, subject = strings.TrimSpace(issuer), strings.TrimSpace(subject)
	if userID == "" || issuer == "" || subject == "" {
		return false, errors.New("storage: SSO 绑定参数不能为空")
	}
	bound := false
	err := s.withWrite(func() error {
		res := s.db.WithContext(ctx).Model(&User{}).
			Where("id = ? AND (sso_issuer = '' OR sso_issuer IS NULL) AND (sso_subject = '' OR sso_subject IS NULL)", userID).
			Updates(map[string]any{
				"sso_issuer": issuer, "sso_subject": subject, "updated_at": time.Now(),
			})
		if res.Error != nil {
			return res.Error
		}
		bound = res.RowsAffected == 1
		return nil
	})
	return bound, err
}
