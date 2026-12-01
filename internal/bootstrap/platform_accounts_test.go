package bootstrap

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/oekit/logx"

	"github.com/yi-nology/argus/internal/config"
	"github.com/yi-nology/argus/internal/storage"
)

// LoadPlatformAccounts：DB 平台账户行并入 cfg.Platforms；nil 面 / 读失败
// 只告警不阻断；空 Key 跳过。
func TestLoadPlatformAccounts(t *testing.T) {
	// nil 面安全。
	LoadPlatformAccounts(nil, nil, logx.Nop())

	store, err := storage.Open(filepath.Join(t.TempDir(), "pa.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()

	cfg := &config.Config{}
	// 正常行并入。
	if err := store.UpsertPlatformAccount(context.Background(), &storage.PlatformAccount{
		TenantID: "default", Key: "gitea", Name: "内部 Gitea", Type: "gitea",
		BaseURL: "https://git.example.com", Token: "tk",
	}); err != nil {
		t.Fatal(err)
	}
	LoadPlatformAccounts(store, cfg, logx.Nop())
	pc, ok := cfg.Platforms["gitea"]
	if !ok {
		t.Fatal("gitea 行应已并入 cfg.Platforms")
	}
	if pc.BaseURL != "https://git.example.com" || pc.Token != "tk" {
		t.Fatalf("并入值不符: %+v", pc)
	}
}
