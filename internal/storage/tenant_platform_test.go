// tenant_platform_test.go —— v9.7.0 实例级平台账户与租户准入存储契约：
// default 命名空间隔离、历史行迁移不删、单默认、override/baseline CRUD。

package storage

import (
	"context"
	"testing"
	"time"

	"github.com/yi-nology/argus/internal/tenant"
)

// TestPlatformAccountInstanceNamespace 新代码只读 tenant_id='default'；
// 历史租户行不生效、迁移复制为 default 且不删除原行。
func TestPlatformAccountInstanceNamespace(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	legacyCtx := tenant.NewContext(ctx, "t1")
	if err := s.db.WithContext(legacyCtx).Create(&PlatformAccount{
		TenantID: "t1", Key: "gitea", Name: "legacy", Type: "gitea",
		Token: "legacy-token", IsDefault: true, UpdatedAt: time.Now(),
	}).Error; err != nil {
		t.Fatal(err)
	}
	// default 命名空间无行：历史行不生效。
	row, err := s.GetPlatformAccount(ctx, "gitea")
	if err != nil || row != nil {
		t.Fatalf("历史租户行不应可见：row=%+v err=%v", row, err)
	}
	// 迁移：复制为 default（优先 is_default），保留原行。
	if _, err := s.migratePlatformAccountsInstance(ctx); err != nil {
		t.Fatal(err)
	}
	row, err = s.GetPlatformAccount(ctx, "gitea")
	if err != nil || row == nil {
		t.Fatalf("迁移后 default 行缺失：row=%+v err=%v", row, err)
	}
	if row.TenantID != "default" || row.Token != "legacy-token" || !row.IsDefault {
		t.Fatalf("迁移复制值不符：%+v", row)
	}
	var all int64
	if err := s.db.WithContext(tenant.WithoutScope(ctx)).
		Table("platform_accounts").Count(&all).Error; err != nil {
		t.Fatal(err)
	}
	if all != 2 {
		t.Fatalf("迁移不得删除历史行：all=%d want 2", all)
	}
	// 删除只删 default 行，历史行保留。
	if _, err := s.DeletePlatformAccount(ctx, "gitea"); err != nil {
		t.Fatal(err)
	}
	all = 0
	if err := s.db.WithContext(tenant.WithoutScope(ctx)).
		Table("platform_accounts").Count(&all).Error; err != nil {
		t.Fatal(err)
	}
	if all != 1 {
		t.Fatalf("删除 default 行后历史行应保留：all=%d want 1", all)
	}
}

// TestPlatformAccountSingleDefaultStorage 写入事务内单默认不变式。
func TestPlatformAccountSingleDefaultStorage(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	for _, key := range []string{"gitea", "gitlab"} {
		if err := s.UpsertPlatformAccount(ctx, &PlatformAccount{
			Key: key, Name: key, Type: key, Token: "t-" + key,
			IsDefault: true, UpdatedAt: time.Now(),
		}); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := s.ListPlatformAccounts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	def := ""
	for _, r := range rows {
		if r.IsDefault {
			if def != "" {
				t.Fatalf("多默认：%s 与 %s", def, r.Key)
			}
			def = r.Key
		}
	}
	if def != "gitlab" {
		t.Fatalf("默认应为最后写入 gitlab，got %q", def)
	}
}

// TestTenantPlatformOverrideAndBaseline 基线幂等捕获 + override CRUD + 租户聚合。
func TestTenantPlatformOverrideAndBaseline(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()

	captured, err := s.CapturePlatformBaselineIfAbsent(ctx, []string{"gitlab", "gitea"})
	if err != nil || !captured {
		t.Fatalf("首次捕获：captured=%v err=%v", captured, err)
	}
	captured, err = s.CapturePlatformBaselineIfAbsent(ctx, []string{"gitea"})
	if err != nil || captured {
		t.Fatalf("重复捕获应 no-op：captured=%v err=%v", captured, err)
	}
	platforms, ok, err := s.GetPlatformBaseline(ctx)
	if err != nil || !ok || !platforms["gitlab"] || !platforms["gitea"] {
		t.Fatalf("基线读取不符：%+v ok=%v err=%v", platforms, ok, err)
	}

	if err := s.UpsertTenantPlatformOverride(ctx, &TenantPlatformOverride{
		TenantID: "t1", Platform: "gitea", Enabled: false,
		UpdatedBy: "fp", UpdatedAt: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	row, err := s.GetTenantPlatformOverrideFor(ctx, "t1", "gitea")
	if err != nil || row == nil || row.Enabled {
		t.Fatalf("override 读取不符：row=%+v err=%v", row, err)
	}
	all, err := s.ListAllTenantPlatformOverrides(ctx)
	if err != nil || len(all) != 1 {
		t.Fatalf("override 全量：%d err=%v", len(all), err)
	}
	known, err := s.ListKnownTenantIDs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, id := range known {
		seen[id] = true
	}
	if !seen["default"] || !seen["t1"] {
		t.Fatalf("租户聚合缺 default/t1：%v", known)
	}
	deleted, err := s.DeleteTenantPlatformOverride(ctx, "t1", "gitea")
	if err != nil || !deleted {
		t.Fatalf("delete：%v err=%v", deleted, err)
	}
	deleted, err = s.DeleteTenantPlatformOverride(ctx, "t1", "gitea")
	if err != nil || deleted {
		t.Fatalf("delete 幂等：%v err=%v", deleted, err)
	}
}
