package dbcopy

import (
	"path/filepath"
	"testing"

	"github.com/yi-nology/argus/internal/sqlitex"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/yi-nology/argus/internal/storage"
)

// TestCopyAllCopiesNonLegacyTables 验证 dbcopy 迁移全部 storage.DBCopyModels 表，
// 而非仅旧硬编码的 10 张表（避免 users/sessions/merge_operations/webhook_subscriptions 等静默丢失）。
func TestCopyAllCopiesNonLegacyTables(t *testing.T) {
	srcPath := filepath.Join(t.TempDir(), "src.db")
	dstPath := filepath.Join(t.TempDir(), "dst.db")

	st, err := storage.Open(srcPath)
	if err != nil {
		t.Fatalf("open src store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	ctx := t.Context()
	if err := st.CreateMergeOp(ctx, &storage.MergeOp{
		Platform: "github", Owner: "acme", Repo: "app", Number: "9",
		ExpectedRemoteHead: "abc123",
	}); err != nil {
		t.Fatalf("seed merge_op: %v", err)
	}
	if err := st.CreateWebhookSubscription(ctx, &storage.WebhookSubscription{
		Name: "ci", URL: "https://example.invalid/hook", Secret: "s",
		EventTypes: "*", Status: storage.WebhookSubStatusActive,
	}); err != nil {
		t.Fatalf("seed webhook_sub: %v", err)
	}

	srcDB, err := gorm.Open(sqlitex.Open(srcPath), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	dstDB, err := gorm.Open(sqlitex.Open(dstPath), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	if err := dstDB.AutoMigrate(storage.DBCopyModels()...); err != nil {
		t.Fatalf("dst automigrate: %v", err)
	}
	if _, err := copyAll(srcDB, dstDB); err != nil {
		t.Fatalf("copyAll: %v", err)
	}

	var mergeCnt, subCnt int64
	if err := dstDB.Model(&storage.MergeOp{}).Count(&mergeCnt).Error; err != nil {
		t.Fatal(err)
	}
	if err := dstDB.Model(&storage.WebhookSubscription{}).Count(&subCnt).Error; err != nil {
		t.Fatal(err)
	}
	if mergeCnt != 1 || subCnt != 1 {
		t.Fatalf("非旧 10 表数据未拷贝完整: merge_operations=%d webhook_subscriptions=%d", mergeCnt, subCnt)
	}
}
