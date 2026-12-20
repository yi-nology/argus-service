// config_file_test.go —— 配置文件层（ARGUS_CONFIG_FILE）：文件优先语义 +
// 严格模式未知键 fail-fast + 文件缺失降级。
package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadFileOverlayFileWins(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "argus.yaml")
	// 文件：addr 与 maxConcurrentTasks 有值；env 只设 addr
	if err := os.WriteFile(path, []byte("addr: \":9999\"\nmaxconcurrenttasks: 7\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ARGUS_CONFIG_FILE", path)
	t.Setenv("ARGUS_ADDR", ":8888")

	cfg := loadCoreConfig()
	if err := LoadFileOverlay(cfg); err != nil {
		t.Fatalf("overlay: %v", err)
	}
	// 文件优先（core LoadBootstrap 默认语义）：文件显式值覆盖 env
	if cfg.Addr != ":9999" {
		t.Fatalf("文件应优先，got %q", cfg.Addr)
	}
	// 文件补缺：env 未设的字段取文件值（yaml 默认字段名映射）
	if cfg.MaxConcurrentTasks != 7 {
		t.Fatalf("文件值应补缺（env 未设），got %d", cfg.MaxConcurrentTasks)
	}
}

func TestLoadFileOverlayStrictRejectsUnknownKey(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "argus.yaml")
	if err := os.WriteFile(path, []byte("addr: \":8888\"\nunknown_key_typo: 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ARGUS_CONFIG_FILE", path)

	cfg := loadCoreConfig()
	err := LoadFileOverlay(cfg)
	if err == nil {
		t.Fatal("严格模式未知键应 fail-fast")
	}
}

func TestLoadFileOverlayMissingFileDegrades(t *testing.T) {
	t.Setenv("ARGUS_CONFIG_FILE", filepath.Join(t.TempDir(), "nope.yaml"))
	cfg := loadCoreConfig()
	if err := LoadFileOverlay(cfg); err != nil {
		t.Fatalf("文件缺失应降级 nil，got %v", err)
	}
}

func TestLoadFileOverlayUnsetNoop(t *testing.T) {
	os.Unsetenv("ARGUS_CONFIG_FILE")
	cfg := loadCoreConfig()
	if err := LoadFileOverlay(cfg); err != nil {
		t.Fatalf("未设置应 noop，got %v", err)
	}
}

func TestLoadFileOverlayExplicitZeroValues(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "argus.yaml")
	// 显式关闭 bool / 置 0 应覆盖既有非零配置；未声明字段保持原值不变。
	if err := os.WriteFile(path, []byte("skipdraft: false\ntaskretentiondays: 0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ARGUS_CONFIG_FILE", path)

	cfg := loadCoreConfig()
	cfg.SkipDraft = true
	cfg.TaskRetentionDays = 30
	cfg.MaxConcurrentTasks = 4
	if err := LoadFileOverlay(cfg); err != nil {
		t.Fatalf("overlay: %v", err)
	}
	if cfg.SkipDraft {
		t.Fatal("YAML 显式 false 应关闭 SkipDraft")
	}
	if cfg.TaskRetentionDays != 0 {
		t.Fatalf("YAML 显式 0 应清零 TaskRetentionDays, got %d", cfg.TaskRetentionDays)
	}
	if cfg.MaxConcurrentTasks != 4 {
		t.Fatalf("YAML 未声明字段应保持 env 值 4, got %d", cfg.MaxConcurrentTasks)
	}
}

func TestLoadSnapshotsEnvPlatformsBeforeOverlay(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "argus.yaml")
	if err := os.WriteFile(path, []byte("platforms:\n  gitee:\n    baseurl: https://yaml.example.invalid/api/v3\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ARGUS_CONFIG_FILE", path)
	t.Setenv("ARGUS_GITEE_URL", "https://env.example.invalid/api/v3")

	cfg := Load()
	if got := cfg.Platforms["gitee"].BaseURL; got != "https://yaml.example.invalid/api/v3" {
		t.Fatalf("文件层应覆盖合并态 BaseURL, got %q", got)
	}
	envPC, ok := EnvPlatform(cfg, "gitee")
	if !ok || envPC.BaseURL != "https://env.example.invalid/api/v3" {
		t.Fatalf("platformEnv 快照必须保持纯 env 基线, got (%+v, %v)", envPC, ok)
	}
}
