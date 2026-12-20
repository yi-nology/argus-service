package sastscan

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/oagentkit/tools/sast"
)

// TestFilterRegularFiles 软链剔除（v3.134.1）：外部扫描工具跟随软链读宿主文件、
// 以 finding 形式外带——清单里只许常规文件。
func TestFilterRegularFiles(t *testing.T) {
	dir := t.TempDir()
	regular := filepath.Join(dir, "app.go")
	if err := os.WriteFile(regular, []byte("package app\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/proc/self/environ", filepath.Join(dir, "leak.go")); err != nil {
		t.Skip(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "sub.go"), 0o755); err != nil { // 目录伪装成 .go
		t.Fatal(err)
	}
	got := filterRegularFiles(dir, []string{"app.go", "leak.go", "sub.go", "missing.go"})
	if len(got) != 1 || got[0] != "app.go" {
		t.Errorf("filterRegularFiles = %v, want [app.go]", got)
	}
}

func TestRunAllSymlinksDoesNotEscalateToFullRepo(t *testing.T) {
	dir := t.TempDir()
	if err := os.Symlink("/etc/hosts", filepath.Join(dir, "leak.go")); err != nil {
		t.Skip(err)
	}
	// 即使配置了不存在的工具二进制，若非空聚焦清单过滤后全空，必须早退不触发扫描（否则全仓扫描会报 Err）。
	outcomes := Run(t.Context(), sast.Config{GitleaksBin: "/nonexistent-gitleaks"}, dir, "", []string{"leak.go"}, nil)
	if len(outcomes) != 0 {
		t.Fatalf("全软链聚焦清单应早退不触发全仓扫描，got %d outcomes", len(outcomes))
	}
}
