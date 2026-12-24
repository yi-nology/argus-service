// store_impl_merge_op.go —— merge_operations 读写面的包级实现
// （转发壳在 merge_op.go，god object 判据按实质方法数计）。

package storage

import (
	"context"
	"time"

	"github.com/yi-nology/argus/internal/tenant"
)

// doneReviewVerdictsForHead 的包级实现（转发壳见 merge_op.go）。
// 多任务混合裁决用：一票否决须看全集，不能只看最近一条——较早的
// request_changes 会被较晚 finished 的 approve/comment 遮蔽。
func doneReviewVerdictsForHead(s *Store, ctx context.Context, platform, owner, repo, number, headSHA string) ([]string, error) {
	if headSHA == "" {
		return nil, nil
	}
	kinds := reviewKindList()
	var verdicts []string
	err := wherePR(s.db.WithContext(ctx), platform, owner, repo, number).
		Model(&Task{}).
		Where("head_sha = ? AND status = ? AND verdict <> '' AND kind IN ?", headSHA, StatusDone, kinds).
		Pluck("verdict", &verdicts).Error
	return verdicts, err
}

// pruneMergeOps 的包级实现（转发壳见 merge_op.go）。
func pruneMergeOps(s *Store, ctx context.Context, olderThan time.Time) (int64, error) {
	// 保留期清理是全局卫生操作：显式 WithoutScope（非 default 租户同样清理）。
	ctx = tenant.WithoutScope(ctx)
	var n int64
	err := s.withWrite(func() error {
		q := s.db.WithContext(ctx).Model(&MergeOp{}).
			Where("status IN ?", []string{MergeOpMerged, MergeOpFailed, MergeOpExpired, MergeOpRejected}).
			Where("updated_at < ?", olderThan).
			Delete(&MergeOp{})
		n = q.RowsAffected
		return q.Error
	})
	return n, err
}
