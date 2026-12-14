// store_impl_rpolicy_binding.go —— ReviewPolicy 仓库绑定存储实现（批次 1b）。
// 坐标同租户唯一（唯一索引兜底）；upsert=同坐标覆盖换 policy；policy 存在性
// 校验在 service 层（信任锚）+ 本包事务锚（P2-3，见 upsert 注释）。

package storage

import (
	"context"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// upsertReviewPolicyBinding 绑定仓库坐标（同坐标覆盖换 policy；幂等）。
//
// P2-3：原「读→分支→写」三步非原子——并发双插撞唯一索引上抛 500；且与
// 删除路径的「查绑定→软删」两步各有窗口（检查后被删 / 删后落绑 → 悬空
// 绑定指向已删策略）。改为：
//  1. 单语句 clause.OnConflict 原子 upsert——并发同坐标不再撞库，
//     created_by/created_at 保留原绑定方（仅覆盖 policy_id）；
//  2. 事务锚 anchorPolicyAlive：同事务锁策略行（FOR UPDATE；SQLite 单写者
//     跳过行锁，由 withWrite 串行化）复校验存在且未删——与
//     softDeleteReviewPolicy 同锁序（先锁策略行、再动绑定表），两侧互斥：
//     绑定先落则删除数到绑定拒删，删除先落则锚读不到行 → 404。
//
// 发布态校验留在 service 信任锚（无需进事务）：status 无回退路径——仅
// publish 前进与 delete 终态（updateReviewPolicy 无 status 字段），
// delete 已被本锚覆盖。
func upsertReviewPolicyBinding(s *Store, ctx context.Context, u ReviewPolicyBindingUpsert) error {
	return s.withWrite(func() error {
		return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			if err := anchorPolicyAlive(s, tx, u.PolicyID); err != nil {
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
			return tx.Clauses(clause.OnConflict{
				Columns: []clause.Column{
					{Name: "tenant_id"}, {Name: "platform"},
					{Name: "owner"}, {Name: "repo"},
				},
				DoUpdates: clause.AssignmentColumns([]string{"policy_id"}),
			}).Create(&nb).Error
		})
	})
}

// anchorPolicyAlive 事务锚：策略行存在且未软删（行锁读——与删除侧同锁
// 串行化；不存在/已删归一 ErrReviewPolicyNotFound → service 404）。
func anchorPolicyAlive(s *Store, tx *gorm.DB, policyID string) error {
	var p ReviewPolicy
	q := tx.Where("id = ? AND deleted_at IS NULL", policyID)
	if !s.isSQLite() {
		q = q.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	if err := q.First(&p).Error; err != nil {
		return mapRPolicyErr(err)
	}
	return nil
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
