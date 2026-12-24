package impactview

// #333 回归：影响面非 Go 词法扫描不得跟随符号链接读仓外宿主文件（可指向
// /dev/zero 放大内存），超大常规文件也不得整读（有界读取）。

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestScanScriptsSkipsSymlinkAndOversized 词法面只收常规文件且有界读取。
func TestScanScriptsSkipsSymlinkAndOversized(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	secret := filepath.Join(outside, "secret.yaml")
	if err := os.WriteFile(secret, []byte("password: SUPER_SECRET_LEAK\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "ok.sh"), []byte("echo ok\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, filepath.Join(root, "evil.yaml")); err != nil {
		t.Skipf("symlink 不可用: %v", err)
	}
	if _, err := os.Stat("/dev/zero"); err == nil {
		_ = os.Symlink("/dev/zero", filepath.Join(root, "zero.sh"))
	}
	big := filepath.Join(root, "big.sh")
	if err := os.WriteFile(big, []byte("#!/bin/sh\n"+strings.Repeat("a", maxScriptReadBytes+1)), 0o644); err != nil {
		t.Fatal(err)
	}

	for _, p := range scanScriptPaths(root) {
		if p == "evil.yaml" || p == "zero.sh" {
			t.Errorf("scanScriptPaths 收集了非常规文件（软链/设备）: %q", p)
		}
	}
	sg := scanScripts(root, time.Now().Add(5*time.Second))
	if sg == nil {
		t.Fatal("正常脚本文件应产出词法图")
	}
	if _, ok := sg.byRel["ok.sh"]; !ok {
		keys := make([]string, 0, len(sg.byRel))
		for k := range sg.byRel {
			keys = append(keys, k)
		}
		t.Errorf("正常常规文件应被解析: %v", keys)
	}
	for _, bad := range []string{"evil.yaml", "zero.sh", "big.sh"} {
		if _, ok := sg.byRel[bad]; ok {
			t.Errorf("非常规/超大文件不应被解析（#333）: %q", bad)
		}
	}
}
