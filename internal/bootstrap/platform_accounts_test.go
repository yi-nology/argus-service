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

// EnsurePlatformBaseline：首启捕获已装配平台；无凭证平台不入基线；幂等。
func TestEnsurePlatformBaseline(t *testing.T) {
	EnsurePlatformBaseline(nil, nil, logx.Nop()) // nil 面安全

	store, err := storage.Open(filepath.Join(t.TempDir(), "baseline.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	cfg := &config.Config{Platforms: map[string]config.PlatformConfig{
		"gitlab": {Token: "tk"},
		"gitea":  {BaseURL: "https://git.example.com"}, // 无 token：未装配
	}}
	EnsurePlatformBaseline(store, cfg, logx.Nop())
	platforms, captured, err := store.GetPlatformBaseline(context.Background())
	if err != nil || !captured {
		t.Fatalf("基线未捕获：captured=%v err=%v", captured, err)
	}
	if !platforms["gitlab"] || platforms["gitea"] {
		t.Fatalf("基线集合不符：%v", platforms)
	}
	// 幂等：第二次不再改写（平台集合变化也不动）。
	cfg.Platforms["gitea"] = config.PlatformConfig{Token: "late"}
	EnsurePlatformBaseline(store, cfg, logx.Nop())
	platforms, _, err = store.GetPlatformBaseline(context.Background())
	if err != nil || platforms["gitea"] {
		t.Fatalf("重复捕获不应改写基线：%v err=%v", platforms, err)
	}
}
