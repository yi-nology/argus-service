package impactview

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func rmWrite(t *testing.T, dir, rel, content string) {
	t.Helper()
	p := filepath.Join(dir, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func edgeOf(s *Snapshot, rel string) int {
	n := 0
	for _, e := range s.Edges {
		if e.Rel == rel {
			n++
		}
	}
	return n
}

func TestRepoMapGoImportDirs(t *testing.T) {
	dir := t.TempDir()
	rmWrite(t, dir, "go.mod", "module example.com/rm\n\ngo 1.22\n")
	rmWrite(t, dir, "pkga/a.go", `package pkga

func F() {}
`)
	rmWrite(t, dir, "pkgb/b.go", `package pkgb

import "example.com/rm/pkga"

func G() { pkga.F() }
`)
	s := BuildRepoMap(dir, 5*time.Second)
	if edgeOf(s, RelImport) == 0 {
		t.Fatalf("pkgb→pkga import 边缺失: %+v", s.Edges)
	}
	if _, ok := dirNode(s, "pkga"); !ok {
		t.Fatalf("pkga 目录节点缺失: %+v", s.Nodes)
	}
	if s.Risk.Score != 0 {
		t.Fatalf("仓库全图不评分, 实得 %d", s.Risk.Score)
	}
}

func TestRepoMapShellSourceCrossDir(t *testing.T) {
	dir := t.TempDir()
	rmWrite(t, dir, "lib/common.sh", "db_connect() { :; }\n")
	rmWrite(t, dir, "bin/apply.sh", "source \"$(dirname \"$0\")/../lib/common.sh\"\n")
	s := BuildRepoMap(dir, 5*time.Second)
	if edgeOf(s, RelSource) == 0 {
		t.Fatalf("bin→lib source 聚合边缺失: %+v", s.Edges)
	}
}

// TestRepoMapYAMLPathRefSourceAggregates YAML/Helm 路径引用（kustomize
// resources/patches）按 RelSource 聚合（文件装载语义，2026-12-11 校准——
// 此前误记 RelImport）。
func TestRepoMapYAMLPathRefSourceAggregates(t *testing.T) {
	dir := t.TempDir()
	rmWrite(t, dir, "base/base.yaml", "apiVersion: v1\nkind: ConfigMap\n")
	rmWrite(t, dir, "overlays/prod/kustomization.yaml", "resources:\n- ../../base/base.yaml\n")
	s := BuildRepoMap(dir, 5*time.Second)
	if edgeOf(s, RelSource) == 0 {
		t.Fatalf("kustomize 路径引用应按 RelSource 聚合: %+v", s.Edges)
	}
}

func TestRepoMapSQLLineageAggregates(t *testing.T) {
	dir := t.TempDir()
	rmWrite(t, dir, "sql/01.sql", "CREATE TABLE iam_tenant (id int);\n")
	rmWrite(t, dir, "bin/dump.sql", "psql -c 'SELECT * FROM iam_tenant'\n")
	// 读方放独立目录：血缘聚合到目录对（同目录自环在目录图被过滤）
	rmWrite(t, dir, "report/read.sql", "SELECT count(*) FROM iam_tenant;\n")
	s := BuildRepoMap(dir, 5*time.Second)
	if edgeOf(s, RelLineage) == 0 {
		t.Fatalf("写/读目录血缘聚合边缺失: %+v", s.Edges)
	}
}

func TestRepoMapEmptyRepoNote(t *testing.T) {
	dir := t.TempDir()
	rmWrite(t, dir, "README.md", "# doc only\n")
	s := BuildRepoMap(dir, 5*time.Second)
	if len(s.Nodes) != 0 || !strings.Contains(strings.Join(s.Notes, "|"), "地图为空") {
		t.Fatalf("纯文档仓应空图+注明: nodes=%d notes=%v", len(s.Nodes), s.Notes)
	}
}

// TestBuildRepoMapIsolatedDirs 孤岛目录兜底（v6.1.3 回归钉子）：单包仓/无跨包
// import 的仓此前零节点 → 分享页 502「无可视化节点（空图）」——每个被审查的
// 单包仓都产出死链分享页。有文件的目录必须入图。
func TestBuildRepoMapIsolatedDirs(t *testing.T) {
	root := t.TempDir()
	write := func(rel, content string) {
		p := filepath.Join(root, filepath.FromSlash(rel))
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, []byte(content), 0o644)
	}
	write("go.mod", "module demo\n\ngo 1.24\n")
	// 单包仓：全在根，零 import 边。
	write("validator.go", "package demo\n\nfunc Validate() {}\n")
	write("helper.go", "package demo\n\nfunc Helper() {}\n")
	// 孤岛子包：有文件但无任何 import。
	write("isolated/a.go", "package isolated\n\nfunc A() {}\n")
	snap := BuildRepoMap(root, 30*time.Second)
	if len(snap.Nodes) == 0 {
		t.Fatalf("有 Go 文件的仓不应空图，notes=%v", snap.Notes)
	}
	got := map[string]bool{}
	for _, n := range snap.Nodes {
		got[n.ID] = true
	}
	if !got["pkg:."] {
		t.Errorf("根目录节点（pkg:.）应入图: %v", got)
	}
	if !got["pkg:isolated"] {
		t.Errorf("孤岛子包节点应入图: %v", got)
	}
	// v6.1.4 小仓文件级展开：文件节点 + contains 边 + Detail 导出符号清单。
	if !got["file:validator.go"] {
		t.Errorf("小仓文件节点应入图: %v", got)
	}
	hasContains := false
	for _, e := range snap.Edges {
		if e.Rel == RelContains && e.From == "pkg:." && e.To == "file:validator.go" {
			hasContains = true
		}
	}
	if !hasContains {
		t.Errorf("根目录→validator.go contains 边缺失: %v", snap.Edges)
	}
	var validator *Node
	for i := range snap.Nodes {
		if snap.Nodes[i].ID == "file:validator.go" {
			validator = &snap.Nodes[i]
		}
	}
	if validator == nil || !strings.Contains(validator.Detail, "Validate()") {
		t.Errorf("文件节点 Detail 应带导出符号清单: %+v", validator)
	}
}

// TestBuildRepoMapNonGoIsolatedDirs 非 Go 脚本仓孤岛目录兜底（P1-1，43 obs/ops/tools 实测）：
// 动态 source 路径导致静态零边时，不应空图返回 502，应按脚本所在目录产出目录节点。
func TestBuildRepoMapNonGoIsolatedDirs(t *testing.T) {
	dir := t.TempDir()
	rmWrite(t, dir, "agent/ctl.sh", "#!/usr/bin/env bash\n. \"$(dirname \"${BASH_SOURCE[0]}\")/../lib/common.sh\"\n")
	rmWrite(t, dir, "lib/common.sh", "#!/usr/bin/env bash\nsk_load() { :; }\n")
	rmWrite(t, dir, "qa/check.py", "def main():\n    pass\n")
	snap := BuildRepoMap(dir, 5*time.Second)
	got := map[string]bool{}
	for _, n := range snap.Nodes {
		got[n.ID] = true
	}
	for _, want := range []string{"pkg:agent", "pkg:lib", "pkg:qa"} {
		if !got[want] {
			t.Fatalf("非 Go 仓目录节点 %s 缺失: got=%v notes=%v", want, got, snap.Notes)
		}
	}
	emptyHTML := RenderEmptyRepoHTML("obs/doc", []string{"地图为空"})
	if !strings.Contains(emptyHTML, "Argus 仓库代码地图") || !strings.Contains(emptyHTML, "地图为空") {
		t.Fatalf("空态页内容异常: %q", emptyHTML)
	}
}

// TestBuildRepoMapCapNoDanglingEdgesDeterministic 目录数超 MaxMapDirs（#335）：
// ① 触顶要置截断标记；② 不得留下端点不在 nodes 中的悬挂边；③ 保留节点/边
// 确定（map 随机序会让两轮地图不同）。
func TestBuildRepoMapCapNoDanglingEdgesDeterministic(t *testing.T) {
	root := t.TempDir()
	rmWrite(t, root, "go.mod", "module example.com/big\n\ngo 1.22\n")
	const total = MaxMapDirs + 10
	target := "example.com/big/" + fmt.Sprintf("d%03d", total-1)
	for i := 0; i < total; i++ {
		body := "package p\n\n"
		if i != total-1 {
			body += "import _ \"" + target + "\"\n"
		}
		rmWrite(t, root, fmt.Sprintf("d%03d/a.go", i), body)
	}
	a := BuildRepoMap(root, 30*time.Second)
	b := BuildRepoMap(root, 30*time.Second)
	if !a.Stats.Truncated || !b.Stats.Truncated {
		t.Fatalf("目录触顶必须置 Truncated: a=%+v notes=%v", a.Stats, a.Notes)
	}
	if len(a.Nodes) > MaxMapDirs {
		t.Fatalf("节点数超上限 %d: %d", MaxMapDirs, len(a.Nodes))
	}
	present := map[string]bool{}
	for _, n := range a.Nodes {
		present[n.ID] = true
	}
	for _, e := range a.Edges {
		if !present[e.From] || !present[e.To] {
			t.Fatalf("存在悬挂边（端点不在节点集）: %+v（nodes=%d）", e, len(a.Nodes))
		}
	}
	nodeIDs := func(s *Snapshot) []string {
		out := make([]string, 0, len(s.Nodes))
		for _, n := range s.Nodes {
			out = append(out, n.ID)
		}
		return out
	}
	edgeIDs := func(s *Snapshot) []string {
		out := make([]string, 0, len(s.Edges))
		for _, e := range s.Edges {
			out = append(out, e.From+"->"+e.To+":"+e.Rel)
		}
		return out
	}
	if !slices.Equal(nodeIDs(a), nodeIDs(b)) || !slices.Equal(edgeIDs(a), edgeIDs(b)) {
		t.Fatal("两次构建节点/边不一致（map 遍历随机序未收敛）")
	}
}
