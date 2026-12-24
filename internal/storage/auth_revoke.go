// auth_revoke.go —— 会话吊销存储面（登出）：返回实际受影响行数，0 行不得伪装成功（#314）。

package storage

import (
	"context"
	"time"
)

// RevokeSession 撤销会话（登出），返回实际受影响行数（0 = 会话不存在/已撤销/已过期）。
// 调用方必须按 0 行判为未吊销，不能把空更新当成成功。
func (s *AuthStore) RevokeSession(ctx context.Context, token string) (int64, error) {
	var affected int64
	err := s.withWrite(func() error {
		now := time.Now()
		res := s.db.WithContext(ctx).Model(&Session{}).
			Where("token_hash = ? AND revoked_at IS NULL", HashToken(token)).
			Update("revoked_at", now)
		if res.Error != nil {
			return res.Error
		}
		affected = res.RowsAffected
		return nil
	})
	return affected, err
}
