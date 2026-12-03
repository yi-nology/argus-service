package storage

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"gorm.io/gorm"
)

// TestPruneTasksDoesNotInfiniteLoopOverBatchSize 回归 43 生产 30 天满期事故：
// 当超龄终态任务 >= 500 行时，pruneTasks 必须过滤 deleted_at IS NULL，
// 避免每轮重复选出同一批已软删行陷入启动死循环。
func TestPruneTasksDoesNotInfiniteLoopOverBatchSize(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "prune_loop.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	ctx := context.Background()

	oldAt := time.Now().Add(-40 * 24 * time.Hour)
	if err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		for i := range 505 {
			row := Task{
				ID: fmt.Sprintf("t-old-%04d", i), Kind: "code_review", TenantID: "default",
				Platform: "gitlab", Owner: "org", Repo: "app", Number: fmt.Sprintf("%d", i+1),
				HeadSHA: fmt.Sprintf("sha-%04d", i), Status: StatusDone,
				CreatedAt: oldAt, UpdatedAt: oldAt,
			}
			if err := tx.Create(&row).Error; err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	cutoff := time.Now().Add(-30 * 24 * time.Hour)
	n, err := s.PruneTasks(ctx, cutoff)
	if err != nil {
		t.Fatalf("PruneTasks failed: %v", err)
	}
	if n != 505 {
		t.Fatalf("应精确软删 505 行，got %d", n)
	}
	// 第二次调用必须为 0（不可重复命中已软删行）
	n2, err := s.PruneTasks(ctx, cutoff)
	if err != nil || n2 != 0 {
		t.Fatalf("二次 PruneTasks 应返回 0，got n=%d err=%v", n2, err)
	}
}
