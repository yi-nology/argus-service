package impactview

// #361 回归：函数级 diff 的工作副本侧（diskScriptFuncs）不得跟随符号链接读
// 仓外宿主文件、不得整读超大/无 EOF 文件（#333 的兄弟路径）。

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestDiskScriptFuncsSkipsSymlinkOutOfRepo 符号链接指向仓外宿主文件：不得跟随读取。
func TestDiskScriptFuncsSkipsSymlinkOutOfRepo(t *testing.T) {
	dir := t.TempDir()
	outside := t.TempDir()
	secret := filepath.Join(outside, "secret.sh")
	if err := os.WriteFile(secret, []byte("#!/bin/sh\nleak_fn() {\n  echo secret\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, filepath.Join(dir, "evil.sh")); err != nil {
		t.Skipf("symlink 不可用: %v", err)
	}
	defs, ok := diskScriptFuncs(dir, "evil.sh")
	if ok || len(defs) != 0 {
		t.Fatalf("符号链接不应被跟随读取（#361）：ok=%v defs=%+v", ok, defs)
	}
}

// TestDiskScriptFuncsRejectsOversizedRegularFile 超过读取上限的常规脚本文件：
// 不得整读（base 侧有 maxFuncFileBytes 保护，after 侧同口径）。
func TestDiskScriptFuncsRejectsOversizedRegularFile(t *testing.T) {
	dir := t.TempDir()
	big := filepath.Join(dir, "big.sh")
	body := "big_fn() {\n  echo hi\n}\n" + strings.Repeat("a", maxScriptReadBytes+1)
	if err := os.WriteFile(big, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	defs, ok := diskScriptFuncs(dir, "big.sh")
	if ok || len(defs) != 0 {
		t.Fatalf("超限常规文件应按取不到定义处理（#361）：ok=%v defs=%+v", ok, defs)
	}
}

// TestDiskScriptFuncsRejectsNonRegularDevice 符号链接指向 /dev/zero 类无 EOF
// 非常规文件：必须先判常规文件再读，不能无限读入内存。
func TestDiskScriptFuncsRejectsNonRegularDevice(t *testing.T) {
	if _, err := os.Stat("/dev/zero"); err != nil {
		t.Skip("/dev/zero 不可用")
	}
	dir := t.TempDir()
	if err := os.Symlink("/dev/zero", filepath.Join(dir, "zero.sh")); err != nil {
		t.Skipf("symlink 不可用: %v", err)
	}
	defs, ok := diskScriptFuncs(dir, "zero.sh")
	if ok || len(defs) != 0 {
		t.Fatalf("非常规文件不应被读取（#361）：ok=%v defs=%+v", ok, defs)
	}
}

// TestDiskScriptFuncsReadsNormalScript 正常常规脚本文件不受守卫影响。
func TestDiskScriptFuncsReadsNormalScript(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "ok.sh"),
		[]byte("#!/bin/sh\nok_fn() {\n  echo ok\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	defs, ok := diskScriptFuncs(dir, "ok.sh")
	if !ok || len(defs) != 1 || defs[0].name != "ok_fn" {
		t.Fatalf("正常脚本应可提取定义: ok=%v defs=%+v", ok, defs)
	}
}

// TestDiffScriptFunctionsSymlinkNotFollowed PR 把已跟踪脚本替换为指向仓外的
// 符号链接：函数级 diff 不得把仓外文件里的函数当成新增，并落降级 note。
func TestDiffScriptFunctionsSymlinkNotFollowed(t *testing.T) {
	dir := t.TempDir()
	gitInit(t, dir)
	writeAndCommit(t, dir, "bin/a.sh", "#!/bin/sh\nold_fn() {\n  echo v1\n}\n", "v1")
	outside := t.TempDir()
	secret := filepath.Join(outside, "secret.sh")
	if err := os.WriteFile(secret, []byte("#!/bin/sh\nleak_fn() {\n  echo secret\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	diskPath := filepath.Join(dir, "bin/a.sh")
	if err := os.Remove(diskPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, diskPath); err != nil {
		t.Skipf("symlink 不可用: %v", err)
	}
	ranges := map[string][][2]int{"bin/a.sh": {{2, 2}}}
	fds, notes := diffScriptFunctions(context.Background(), dir, "HEAD", []string{"bin/a.sh"}, ranges)
	for _, fd := range fds {
		if fd.Name == "leak_fn" {
			t.Fatalf("跟随符号链接读到了仓外文件定义（#361）：%+v", fd)
		}
	}
	if len(notes) == 0 || !strings.Contains(strings.Join(notes, "\n"), "非常规") {
		t.Fatalf("工作副本侧非常规文件应落降级 note，实得 %v", notes)
	}
}

// TestDiffScriptFunctionsDeletedFileNoNote 工作副本侧文件确实不存在（删除
// 口径）：报 removed，不落「非常规/超限」note。
func TestDiffScriptFunctionsDeletedFileNoNote(t *testing.T) {
	dir := t.TempDir()
	gitInit(t, dir)
	writeAndCommit(t, dir, "bin/del.sh", "#!/bin/sh\ngone_fn() {\n  echo v1\n}\n", "v1")
	if err := os.Remove(filepath.Join(dir, "bin/del.sh")); err != nil {
		t.Fatal(err)
	}
	fds, notes := diffScriptFunctions(context.Background(), dir, "HEAD", []string{"bin/del.sh"}, nil)
	if got := fdStatusOf(fds, "gone_fn"); got != FuncRemoved {
		t.Fatalf("删除文件应报 removed，实得 %q (%+v)", got, fds)
	}
	if len(notes) != 0 {
		t.Fatalf("删除口径不应落 note，实得 %v", notes)
	}
}
