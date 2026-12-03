// auth_user_manage.go —— 账号全生命周期存储写面：改密、停启用（连带踢会话）、
// 改角色（连带踢会话）、按用户批量吊销会话与撤销待接受邀请。
package storage

import (
	"context"
	"errors"
	"strings"
	"time"

	"gorm.io/gorm"
)

// UpdateUserPassword 更新用户密码（换新盐 + PBKDF2 哈希），并可选吊销除当前会话外的全部活跃会话。
func (s *AuthStore) UpdateUserPassword(ctx context.Context, userID, newPassword, keepTokenRaw string) error {
	if err := ValidatePasswordStrength(newPassword); err != nil {
		return err
	}
	salt, err := RandomSalt()
	if err != nil {
		return err
	}
	hash := HashPassword(salt, newPassword)
	keepHash := ""
	if keepTokenRaw != "" {
		keepHash = HashToken(keepTokenRaw)
	}
	return s.withWrite(func() error {
		return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			now := time.Now()
			res := tx.Model(&User{}).Where("id = ?", userID).Updates(map[string]any{
				"salt":          salt,
				"password_hash": hash,
				"updated_at":    now,
			})
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected == 0 {
				return ErrNotFound
			}
			q := tx.Model(&Session{}).Where("user_id = ? AND revoked_at IS NULL", userID)
			if keepHash != "" {
				q = q.Where("token_hash <> ?", keepHash)
			}
			return q.Update("revoked_at", now).Error
		})
	})
}

// RevokeUserSessions 批量吊销指定用户的全部活跃会话（离职/泄密/重置密码强制下线）。
func (s *AuthStore) RevokeUserSessions(ctx context.Context, userID string) (int64, error) {
	var revoked int64
	err := s.withWrite(func() error {
		now := time.Now()
		res := s.db.WithContext(ctx).Model(&Session{}).
			Where("user_id = ? AND revoked_at IS NULL", userID).
			Update("revoked_at", now)
		revoked = res.RowsAffected
		return res.Error
	})
	return revoked, err
}

// SetUserDisabled 停用或恢复用户账号；停用时同事务吊销全部活跃会话实现秒级下线。
func (s *AuthStore) SetUserDisabled(ctx context.Context, username string, disabled bool) (*User, int64, error) {
	u, err := s.GetUserByUsername(ctx, username)
	if err != nil {
		return nil, 0, err
	}
	var revoked int64
	err = s.withWrite(func() error {
		return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			now := time.Now()
			if err := tx.Model(&User{}).Where("id = ?", u.ID).
				Updates(map[string]any{"disabled": disabled, "updated_at": now}).Error; err != nil {
				return err
			}
			u.Disabled = disabled
			u.UpdatedAt = now
			if disabled {
				res := tx.Model(&Session{}).Where("user_id = ? AND revoked_at IS NULL", u.ID).
					Update("revoked_at", now)
				revoked = res.RowsAffected
				return res.Error
			}
			return nil
		})
	})
	return u, revoked, err
}

// UpdateUserRole 修改用户角色，并同事务吊销其全部活跃会话使新权限即时生效。
func (s *AuthStore) UpdateUserRole(ctx context.Context, username, newRole string) (*User, int64, error) {
	if !ValidRole(newRole) {
		return nil, 0, errors.New("auth: 非法角色")
	}
	u, err := s.GetUserByUsername(ctx, username)
	if err != nil {
		return nil, 0, err
	}
	var revoked int64
	err = s.withWrite(func() error {
		return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			now := time.Now()
			if err := tx.Model(&User{}).Where("id = ?", u.ID).
				Updates(map[string]any{"role": newRole, "updated_at": now}).Error; err != nil {
				return err
			}
			u.Role = newRole
			u.UpdatedAt = now
			res := tx.Model(&Session{}).Where("user_id = ? AND revoked_at IS NULL", u.ID).
				Update("revoked_at", now)
			revoked = res.RowsAffected
			return res.Error
		})
	})
	return u, revoked, err
}

// RevokeInvite 撤销待接受（未使用且未过期）的邀请。
func (s *AuthStore) RevokeInvite(ctx context.Context, inviteID string) (bool, error) {
	inviteID = strings.TrimSpace(inviteID)
	if inviteID == "" {
		return false, errors.New("auth: invite_id 必填")
	}
	var deleted bool
	err := s.withWrite(func() error {
		res := s.db.WithContext(ctx).
			Where("id = ? AND used_at IS NULL", inviteID).
			Delete(&Invite{})
		deleted = res.RowsAffected > 0
		return res.Error
	})
	return deleted, err
}
