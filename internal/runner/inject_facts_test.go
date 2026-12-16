// inject_facts_test.go —— 确定性事实注入（#203）解析/实测/渲染测试。
package runner

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yi-nology/argus/internal/plugin"
)

const (
	tNewHash  = "41124c83fb5fa4322a2b6c3d4e5f60718293a4b5c6d7e8f90123456789abcdef"
	tOldHash  = "5bab9068deadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeef"
	tZeroHash = "0000000000000000000000000000000000000000000000000000000000000000"
)

func TestParseChecksumChanges(t *testing.T) {
	diff := strings.Join([]string{
		"diff --git a/docs/releases.md b/docs/releases.md",
		"--- a/docs/releases.md",
		"+++ b/docs/releases.md",
		"@@ -1,3 +1,3 @@",
		"-" + tOldHash + "  iam/space/version/501.sql.tpl",
		"+" + tNewHash + "  iam/space/version/501.sql.tpl",
		" " + tZeroHash + "  context/only.txt",
		"+" + strings.ToUpper(tNewHash) + " *bin/data.bin",
		"+" + tNewHash + "  /etc/passwd",
	}, "\n")
	got := parseChecksumChanges(diff)
	if len(got) != 3 {
		t.Fatalf("应解析 3 条变更条目（忽略上下文行），got %d: %+v", len(got), got)
	}
	if got[0].Manifest != "docs/releases.md" || got[0].Path != "iam/space/version/501.sql.tpl" {
		t.Fatalf("首条 manifest/path 不符: %+v", got[0])
	}
	if got[0].OldHash != tOldHash || got[0].NewHash != tNewHash {
		t.Fatalf("首条新旧值不符: %+v", got[0])
	}
	if got[1].Path != "bin/data.bin" || got[1].NewHash != tNewHash {
		t.Fatalf("第二条目 path/小写归一大写哈希不符: %+v", got[1])
	}
	if got[2].Path != "/etc/passwd" || got[2].NewHash != tNewHash {
		t.Fatalf("绝对路径条目应保留解析（交 resolveFactPath 拒绝）: %+v", got[2])
	}
}

// TestParseChecksumChangesArgusHeader GitLab 纯 hunk 无 +++ 头，清洗层归属头
// `=== path（性质） ===` 必须能解析出 Manifest（2026-12-16 43 实测）。
func TestParseChecksumChangesArgusHeader(t *testing.T) {
	diff := strings.Join([]string{
		"=== docs/releases.md（修改） ===",
		"@@ -1,2 +1,2 @@",
		"-" + tOldHash + "  iam/space/version/501.sql.tpl",
		"+" + tNewHash + "  iam/space/version/501.sql.tpl",
		"=== new/manifest.lock（新增） ===",
		"+" + tNewHash + "  other/file.txt",
	}, "\n")
	got := parseChecksumChanges(diff)
	if len(got) != 2 {
		t.Fatalf("应解析 2 条（=== 归属头），got %d: %+v", len(got), got)
	}
	if got[0].Manifest != "docs/releases.md" || got[0].OldHash != tOldHash || got[0].NewHash != tNewHash {
		t.Fatalf("首条 manifest/新旧值不符: %+v", got[0])
	}
	if got[1].Manifest != "new/manifest.lock" || got[1].Path != "other/file.txt" {
		t.Fatalf("第二条 manifest/path 不符: %+v", got[1])
	}
	if m, ok := diffManifestOfLine("+++ /dev/null"); !ok || m != "" {
		t.Fatalf("+++ /dev/null 应返回空 manifest: %q %v", m, ok)
	}
}

func TestParseChecksumChangesIgnoresNonChecksum(t *testing.T) {
	diff := "+not-a-sha  path\n+abc123  short\n+++ b/a.sha256\n"
	if got := parseChecksumChanges(diff); len(got) != 0 {
		t.Fatalf("非校验和行不应解析: %+v", got)
	}
}

func TestMeasureAndRenderChecksumFacts(t *testing.T) {
	dir := t.TempDir()
	rel := "iam/space/version/501.sql.tpl"
	full := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte("create table x;\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte("create table x;\n"))
	measured := hex.EncodeToString(sum[:])

	// 一致（对账修复）：实测 == 清单新值。
	changes := []checksumChange{
		{Manifest: "docs/releases.md", Path: rel, OldHash: tOldHash, NewHash: measured},
		{Manifest: "docs/releases.md", Path: "missing/file.tpl", OldHash: tOldHash, NewHash: tNewHash},
		{Manifest: "docs/releases.md", Path: rel, NewHash: tZeroHash}, // 不一致（同路径不同 key 场景单测渲染）
		{Manifest: "docs/releases.md", Path: "../escape.txt", NewHash: tNewHash},
		{Manifest: "docs/absolute.sha256", Path: "/etc/passwd", NewHash: tNewHash},
	}
	facts := measureChecksumFacts(dir, changes, map[string]bool{rel: true})
	if !facts[0].Exists || facts[0].Measured != measured {
		t.Fatalf("实测应命中且等于文件 sha256: %+v (want %s)", facts[0], measured)
	}
	if !facts[0].InDiff {
		t.Fatalf("目标文件在 changedFiles 中应标 InDiff: %+v", facts[0])
	}
	if facts[1].Exists {
		t.Fatalf("不存在的目标文件不应 Exists: %+v", facts[1])
	}
	if facts[2].Exists && facts[2].Measured == facts[2].NewHash {
		t.Fatalf("零值哈希不应与实测一致: %+v", facts[2])
	}
	if facts[3].Exists || facts[3].Resolved != "" || !facts[3].Rejected {
		t.Fatalf("越界路径应拒绝解析并标 Rejected: %+v", facts[3])
	}
	if facts[1].Rejected {
		t.Fatalf("合法路径但文件缺失不应标 Rejected: %+v", facts[1])
	}
	if !facts[4].Rejected || facts[4].Resolved != "" {
		t.Fatalf("绝对路径条目应标 Rejected 且不解析: %+v", facts[4])
	}

	out := renderDeterministicFacts(context.Background(), facts)
	for _, want := range []string{
		"确定性事实：冻结清单 sha256 实测对账",
		"一致 → 本 MR 已同步对账",
		"不一致 → 疑似清单陈旧或内容漂移",
		"未找到该文件，无法实测",
		"路径非法（绝对路径或越出工作副本范围），已拒绝读取",
		"目标文件本 MR 有修改",
		"目标文件本 MR 未修改",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("渲染缺 %q:\n%s", want, out)
		}
	}
	if renderDeterministicFacts(context.Background(), nil) != "" {
		t.Fatalf("无 fact 应返回空串")
	}
}

// TestAttachDeterministicFacts 挂载事实段：写 Artifacts[deterministic_facts]、
// 保留既有 artifact、nil Runner/Store/Log 均安全（无持久化）。
func TestAttachDeterministicFacts(t *testing.T) {
	task := &plugin.Task{Artifacts: map[string]string{"keep": "v"}}
	attachDeterministicFacts(nil, context.Background(), "t-1", task, 2, "SECTION")
	if task.Artifacts[plugin.ArtifactDeterministicFacts] != "SECTION" || task.Artifacts["keep"] != "v" {
		t.Fatalf("nil Runner 仍应挂载并保留既有键: %+v", task.Artifacts)
	}
	// nil Artifacts map 惰性初始化；Runner 有 Log 无 Store 安全。
	var task2 plugin.Task
	attachDeterministicFacts(&Runner{}, context.Background(), "t-2", &task2, 1, "S2")
	if task2.Artifacts[plugin.ArtifactDeterministicFacts] != "S2" {
		t.Fatalf("nil map 应惰性初始化并挂载: %+v", task2.Artifacts)
	}
}

// TestResolveFactPathSymlinkEscape 符号链接越界：相对路径本身合法（无 ..），
// 但经符号链接指向工作副本之外时也必须拒绝（Rejected），不得读取/哈希仓外文件；
// 指向仓内的符号链接仍允许解析。
func TestResolveFactPathSymlinkEscape(t *testing.T) {
	dir := t.TempDir()
	outside := t.TempDir()
	secret := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(secret, []byte("outside"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "docs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, filepath.Join(dir, "docs", "link.txt")); err != nil {
		t.Skipf("symlink 不支持: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "docs", "inside.txt"), []byte("inside"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("inside.txt", filepath.Join(dir, "docs", "goodlink.txt")); err != nil {
		t.Fatal(err)
	}
	if rel, found := resolveFactPath(dir, "docs/locks.sha256", "link.txt"); found || rel != "" {
		t.Fatalf("符号链接逃逸应拒绝解析: rel=%q found=%v", rel, found)
	}
	facts := measureChecksumFacts(dir, []checksumChange{{Manifest: "docs/locks.sha256", Path: "link.txt", NewHash: tNewHash}}, nil)
	if len(facts) != 1 || !facts[0].Rejected || facts[0].Exists {
		t.Fatalf("符号链接逃逸应标 Rejected 且不读取: %+v", facts)
	}
	if rel, found := resolveFactPath(dir, "docs/locks.sha256", "goodlink.txt"); !found || rel != "docs/goodlink.txt" {
		t.Fatalf("仓内符号链接应正常解析: rel=%q found=%v", rel, found)
	}
}

func TestResolveFactPathManifestRelativeAndRemoved(t *testing.T) {
	dir := t.TempDir()
	full := filepath.Join(dir, "docs", "sub", "a.txt")
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte("a"), 0o644); err != nil {
		t.Fatal(err)
	}
	// 清单相对路径（docs/locks.txt 中的 sub/a.txt → docs/sub/a.txt）。
	got, found := resolveFactPath(dir, "docs/locks.txt", "sub/a.txt")
	if !found || got != "docs/sub/a.txt" {
		t.Fatalf("清单相对路径解析不符: got=%q found=%v", got, found)
	}
	// 移除条目（NewHash 空、OldHash 有）→ 渲染走「清单条目被本 MR 移除」。
	changes := []checksumChange{{Manifest: "docs/locks.txt", Path: "sub/a.txt", OldHash: tOldHash}}
	facts := measureChecksumFacts(dir, changes, nil)
	out := renderDeterministicFacts(context.Background(), facts)
	if !strings.Contains(out, "清单条目被本 MR 移除") || !strings.Contains(out, tOldHash) {
		t.Fatalf("移除条目渲染不符:\n%s", out)
	}
}
