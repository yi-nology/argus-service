// platform_account_test.go —— 平台账户存储契约（v8.11.0）：CRUD +
// 「凭据留空=保持原值」语义 + 测试结果回填。
package storage

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func openPlatformAccountStore(t *testing.T) *Store {
	t.Helper()
	st, err := Open(filepath.Join(t.TempDir(), "platform.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func TestPlatformAccountCRUD(t *testing.T) {
	st := openPlatformAccountStore(t)
	ctx := context.Background()

	// 无行 → (nil, nil)。
	got, err := st.GetPlatformAccount(ctx, "gitea")
	if err != nil || got != nil {
		t.Fatalf("empty get: %v %v", got, err)
	}

	row := &PlatformAccount{
		Key: "gitea", Name: "公司 Gitea", Type: "gitea",
		BaseURL: "https://git.example.com", Token: "tok-1", Secret: "sec-1",
		SkipTLS: true, UpdatedBy: "fp-deadbeef", UpdatedAt: time.Now(),
	}
	if err := st.UpsertPlatformAccount(ctx, row); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	got, err = st.GetPlatformAccount(ctx, "gitea")
	if err != nil || got == nil || got.Token != "tok-1" {
		t.Fatalf("reread: %+v err=%v", got, err)
	}

	// 凭据留空=保持原值；可写字段更新。
	upd := &PlatformAccount{
		Key: "gitea", Name: "改名", Type: "gitea",
		BaseURL: "https://git2.example.com", TokenStyle: "private",
		UpdatedAt: time.Now(),
	}
	if err := st.UpsertPlatformAccount(ctx, upd); err != nil {
		t.Fatalf("update: %v", err)
	}
	got, _ = st.GetPlatformAccount(ctx, "gitea")
	if got.Token != "tok-1" || got.Secret != "sec-1" {
		t.Fatal("凭据留空必须保持原值")
	}
	if got.Name != "改名" || got.BaseURL != "https://git2.example.com" || got.TokenStyle != "private" {
		t.Fatalf("可写字段未更新：%+v", got)
	}

	// 列表 + 测试结果回填。
	rows, err := st.ListPlatformAccounts(ctx)
	if err != nil || len(rows) != 1 {
		t.Fatalf("list: %d err=%v", len(rows), err)
	}
	if err := st.UpdatePlatformAccountTest(ctx, "gitea", "ok"); err != nil {
		t.Fatalf("test record: %v", err)
	}
	got, _ = st.GetPlatformAccount(ctx, "gitea")
	if got.LastTestResult != "ok" || got.LastTestAt == nil {
		t.Fatalf("test 留痕未落：%+v", got)
	}

	// 删除幂等。
	if ok, err := st.DeletePlatformAccount(ctx, "gitea"); err != nil || !ok {
		t.Fatalf("delete: %v %v", ok, err)
	}
	if ok, _ := st.DeletePlatformAccount(ctx, "gitea"); ok {
		t.Fatal("二次删除应报未删")
	}
}
