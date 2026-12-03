package requirement

import (
	"os"
	"path/filepath"
	"testing"
)

func TestReadWorkcopyFile_LocalAndSafety(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()

	if err := os.MkdirAll(filepath.Join(root, "cluster", "tests"), 0o755); err != nil {
		t.Fatal(err)
	}
	want := "print('hello')\n"
	if err := os.WriteFile(filepath.Join(root, "cluster", "tests", "env_check_test.py"), []byte(want), 0o644); err != nil {
		t.Fatal(err)
	}
	secret := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(secret, []byte("top-secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, filepath.Join(root, "escape.txt")); err != nil {
		t.Fatal(err)
	}

	got, ok := readWorkcopyFile(root, "cluster/tests/env_check_test.py")
	if !ok || got != want {
		t.Fatalf("正常路径应命中本地 workcopy: ok=%v got=%q", ok, got)
	}
	if _, ok := readWorkcopyFile(root, "../secret.txt"); ok {
		t.Fatal("相对穿越路径必须拒绝")
	}
	if _, ok := readWorkcopyFile(root, "escape.txt"); ok {
		t.Fatal("指向仓库外的符号链接必须拒绝")
	}
	if _, ok := readWorkcopyFile(root, "missing.sh"); ok {
		t.Fatal("不存在文件应返回 false 以触发远端回退")
	}
	if _, ok := readWorkcopyFile("", "cluster/tests/env_check_test.py"); ok {
		t.Fatal("空 workcopy 目录应返回 false")
	}
}
