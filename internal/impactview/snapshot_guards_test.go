// snapshot_guards_test.go —— 快照不变量/容量守卫/评论图渲染纪律测试（原
// snapshot_html_test.go 的非 HTML 部分；自研 HTML 渲染层已由 Archify 取代）。

package impactview

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"testing"

	"github.com/oagentkit/textx/codeintel"
)

func nodeIDs(s *Snapshot) []string {
	var out []string
	for _, n := range s.Nodes {
		out = append(out, n.ID)
	}
	return out
}

// TestNoDanglingEdges 不变量：所有边的端点必须落在节点集内。回归锚——
// v3.183.0 曾因改动包挂边漏 file: 前缀产 3 条悬挂边，渲染面静默丢边。
func TestNoDanglingEdges(t *testing.T) {
	dir := writeFixture(t)
	idx, _ := codeintel.NewIndex(dir, 2000)
	s := Build(context.Background(), Input{
		Dir: dir, ChangedFiles: []string{"pkga/a.go"},
		HunkRanges: changedOf("pkga/a.go"), Index: idx, MaxCommits: -1,
	})
	ids := map[string]bool{}
	for _, n := range s.Nodes {
		ids[n.ID] = true
	}
	for _, e := range s.Edges {
		if !ids[e.From] || !ids[e.To] {
			t.Fatalf("悬挂边: %+v（节点集 %v）", e, nodeIDs(s))
		}
	}
	// module 根标签可读性
	if s := pkgLabel("."); s != "(module 根)" {
		t.Fatalf("pkgLabel(.) = %s", s)
	}
}

// TestSnapshotCapacityGuard 容量守卫（v3.184.1）：大 PR（200 改动文件+大闭包）
// 节点封顶 150、边随端点裁剪无悬挂、JSON ≤48KB、截断注明齐备。
func TestSnapshotCapacityGuard(t *testing.T) {
	s := &Snapshot{Version: SnapshotVersion, Changed: []string{"a/a.go"}}
	// 200 个改动文件节点（L0 场景）+ 每文件一条 caller 边
	for i := range 200 {
		id := "file:pkg" + strconv.Itoa(i) + "/f.go"
		s.Nodes = append(s.Nodes, Node{ID: id, Kind: KindFile, Label: id, Changed: true})
		symID := "sym:pkg" + strconv.Itoa(i) + "/f.go:F"
		s.Nodes = append(s.Nodes, Node{ID: symID, Kind: KindSymbol, Label: "F", Changed: true})
		s.Edges = append(s.Edges, Edge{From: id, To: symID, Rel: RelCaller})
	}
	s.Nodes = append(s.Nodes, Node{ID: "file:a/a.go", Kind: KindFile, Label: "a.go", Changed: true})
	finalize(s)

	if len(s.Nodes) > MaxSnapshotNodes {
		t.Fatalf("节点未封顶: %d", len(s.Nodes))
	}
	ids := map[string]bool{}
	for _, n := range s.Nodes {
		ids[n.ID] = true
	}
	for _, e := range s.Edges {
		if !ids[e.From] || !ids[e.To] {
			t.Fatalf("裁剪后残留悬挂边: %+v", e)
		}
	}
	b, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	if len(b) > MaxSnapshotJSON {
		t.Fatalf("JSON 超体积守卫: %d", len(b))
	}
	if !s.Stats.Truncated {
		t.Fatal("应置 Truncated")
	}
	found := false
	for _, n := range s.Notes {
		if strings.Contains(n, "按影响权重截断") {
			found = true
		}
	}
	if !found {
		t.Fatalf("缺截断注明: %+v", s.Notes)
	}
}

// TestMermaidDropsIsolatedSymbols 可读性纪律（v3.185.1，用户实拍「看不懂」反馈）：
// 孤立改动符号（类型/常量被触达但无调用边）不进 mermaid 图；有调用边的改动
// 符号着黄色 chgsym；边标签动词化。
func TestMermaidDropsIsolatedSymbols(t *testing.T) {
	s := &Snapshot{Version: SnapshotVersion, Changed: []string{"a/a.go"}}
	s.Nodes = append(s.Nodes,
		Node{ID: "file:a/a.go", Kind: KindFile, Label: "a.go", Changed: true},
		Node{ID: "sym:a/a.go:Func", Kind: KindSymbol, Label: "Func", Changed: true},
		// 类型/常量触达形态：无任何调用边 → 应摘除
		Node{ID: "sym:a/a.go:SomeType", Kind: KindSymbol, Label: "SomeType", Changed: true},
		Node{ID: "sym:a/a.go:MaxConst", Kind: KindSymbol, Label: "MaxConst", Changed: true},
		Node{ID: "file:b/b.go", Kind: KindFile, Label: "b.go", Detail: "调用方：Use"},
	)
	s.Edges = append(s.Edges,
		Edge{From: "file:a/a.go", To: "sym:a/a.go:Func", Rel: RelCaller},
		Edge{From: "sym:a/a.go:Func", To: "file:b/b.go", Rel: RelCaller},
	)
	src, _ := RenderMermaidWithStats(s)
	if strings.Contains(src, "SomeType") || strings.Contains(src, "MaxConst") {
		t.Fatalf("孤立符号未摘除:\n%s", src)
	}
	if !strings.Contains(src, "chgsym") {
		t.Fatal("有调用边的改动符号应着 chgsym 黄类")
	}
	if !strings.Contains(src, "波及调用方") {
		t.Fatal("边标签应动词化")
	}
	// 全孤立退化：只剩无边的符号 → 空图（报告段自动省略/降级列表）
	empty := &Snapshot{Version: SnapshotVersion, Changed: []string{"a.go"},
		Nodes: []Node{{ID: "sym:a.go:X", Kind: KindSymbol, Label: "X", Changed: true}}}
	emptySrc, _ := RenderMermaidWithStats(empty)
	if emptySrc != "" {
		t.Fatal("全孤立应返回空图")
	}
}

// TestRenderMermaidPure 渲染纯函数性（v3.185.1 回归锚）：renderMermaid 曾用
// edges[:0] 原地过滤污染 s.Edges,二次渲染（超长聚合路径）产生重复边——
// 同快照连渲两次必须逐字节一致。
func TestRenderMermaidPure(t *testing.T) {
	s := &Snapshot{Version: SnapshotVersion, Changed: []string{"a/a.go"}}
	s.Nodes = append(s.Nodes, Node{ID: "file:a/a.go", Kind: KindFile, Label: "a.go", Changed: true})
	for i := range 10 {
		id := "pkg:p" + strconv.Itoa(i)
		s.Nodes = append(s.Nodes, Node{ID: id, Kind: KindPackage, Label: id})
		s.Edges = append(s.Edges, Edge{From: "file:a/a.go", To: id, Rel: RelImport})
	}
	first, _ := RenderMermaidWithStats(s)
	second, _ := RenderMermaidWithStats(s)
	if first != second {
		t.Fatal("渲染非纯：二次调用输出漂移")
	}
	if len(s.Edges) != 10 {
		t.Fatalf("s.Edges 被渲染污染（len=%d）", len(s.Edges))
	}
}
