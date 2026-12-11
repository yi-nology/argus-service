// store_impl_rpolicy_binding.go —— ReviewPolicy 仓库绑定存储实现（批次 1b）。
// 坐标同租户唯一（唯一索引兜底）；upsert=同坐标覆盖换 policy；policy 存在性
// 校验在 service 层（信任锚）。

package storage

import (
	"context"
	"time"

	"gorm.io/gorm"
)

// upsertReviewPolicyBinding 绑定仓库坐标（同坐标覆盖换 policy；幂等）。
func upsertReviewPolicyBinding(s *Store, ctx context.Context, u ReviewPolicyBindingUpsert) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var b ReviewPolicyBinding
		err := tx.Where("platform = ? AND owner = ? AND repo = ?",
			u.Platform, u.Owner, u.Repo).First(&b).Error
		if err == nil {
			// 已绑定：同 policy 幂等返回；换 policy 更新
			if b.PolicyID == u.PolicyID {
				return nil
			}
			b.PolicyID = u.PolicyID
			return tx.Model(&ReviewPolicyBinding{}).Where("id = ?", b.ID).
				Update("policy_id", u.PolicyID).Error
		}
		if err != gorm.ErrRecordNotFound {
			return err
		}
		nb := ReviewPolicyBinding{
			TenantID:  u.TenantID,
			ID:        NewReviewPolicyBindingID(),
			PolicyID:  u.PolicyID,
			Platform:  u.Platform,
			Owner:     u.Owner,
			Repo:      u.Repo,
			CreatedBy: u.CreatedBy,
			CreatedAt: time.Now(),
		}
		return tx.Create(&nb).Error
	})
}

// deleteReviewPolicyBinding 解绑仓库坐标（幂等；RowsAffected=0 不报错）。
func deleteReviewPolicyBinding(s *Store, ctx context.Context, platform, owner, repo string) error {
	return s.db.WithContext(ctx).
		Where("platform = ? AND owner = ? AND repo = ?", platform, owner, repo).
		Delete(&ReviewPolicyBinding{}).Error
}

// getReviewPolicyBinding 查坐标绑定（无绑定返回 nil, nil）。
func getReviewPolicyBinding(s *Store, ctx context.Context, platform, owner, repo string) (*ReviewPolicyBinding, error) {
	var b ReviewPolicyBinding
	err := s.db.WithContext(ctx).
		Where("platform = ? AND owner = ? AND repo = ?", platform, owner, repo).
		First(&b).Error
	if err == gorm.ErrRecordNotFound {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &b, nil
}

// listReviewPolicyBindings 按 policy 列绑定（created_at 升序）。
func listReviewPolicyBindings(s *Store, ctx context.Context, policyID string, limit, offset int) ([]ReviewPolicyBinding, int64, error) {
	q := s.db.WithContext(ctx).Model(&ReviewPolicyBinding{}).Where("policy_id = ?", policyID)
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var out []ReviewPolicyBinding
	if err := q.Order("created_at ASC").Limit(limit).Offset(offset).Find(&out).Error; err != nil {
		return nil, 0, err
	}
	return out, total, nil
}
