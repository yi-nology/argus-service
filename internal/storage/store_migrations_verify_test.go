package storage

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

// TestVerifySchemaReadyDetectsMissingColumn 验证 verifySchemaReady 对加列迁移的
// fail-closed 门禁：既有表被删列后必须拒绝启动并精确指出 table.column。
func TestVerifySchemaReadyDetectsMissingColumn(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "verify.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	ctx := context.Background()

	if err := s.verifySchemaReady(ctx); err != nil {
		t.Fatalf("完整库应通过 verify: %v", err)
	}
	// 模拟运维漏跑加列迁移：直接 DROP 既有列
	if err := s.db.WithContext(ctx).Exec(
		"ALTER TABLE tasks DROP COLUMN reply_state").Error; err != nil {
		t.Skipf("当前 SQLite 驱动不支持 DROP COLUMN，跳过本用例: %v", err)
	}
	err = s.verifySchemaReady(ctx)
	if err == nil {
		t.Fatal("缺列必须 fail-closed 拒绝启动，got nil")
	}
	if !strings.Contains(err.Error(), "tasks.reply_state") {
		t.Fatalf("错误必须精确指出缺失的 table.column，got %v", err)
	}
	if !strings.Contains(err.Error(), "ARGUS_MIGRATE_MODE=job") {
		t.Fatalf("错误必须给出修复指引，got %v", err)
	}
}
