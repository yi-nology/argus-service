package impactview

import (
	"fmt"
	"strings"
	"testing"

	"github.com/yi-nology/argus/internal/domain"
	"github.com/yi-nology/argus/internal/storage"
)

// TestBuildArchifyIRAggregateBranches 覆盖聚合投影的分支：目录上提、重复短标签、
// 资源/测试类型、compare added/removed、findings/history/funcdiff 归档、连接封顶。
func TestBuildArchifyIRAggregateBranches(t *testing.T) {
	s := &Snapshot{
		Version:   SnapshotVersion,
		Risk:      Risk{Level: RiskLow, Score: 12},
		Changed:   []string{"internal/a/a.go"},
		FuncDiffs: []FuncDiff{{File: "internal/a/a.go", Name: "Run", Status: FuncModified}},
	}
	add := func(id, kind string, changed bool, depth int) {
		s.Nodes = append(s.Nodes, Node{ID: id, Kind: kind, Label: id, Changed: changed, Depth: depth})
	}
	add("file:internal/a/a.go", KindFile, true, 0)
	add("sym:internal/a/a.go:Run", KindSymbol, false, 1)
	add("test:internal/a/a_test.go", KindTest, false, 1)
	add("pkg:internal/a", KindPackage, false, 1)
	for i := 0; i < 10; i++ {
		add(fmt.Sprintf("file:internal/d%02d/f.go", i), KindFile, false, 1)
	}
	add("file:a/x/common/f.go", KindFile, false, 1)
	add("file:b/x/common/f.go", KindFile, false, 1)
	add("file:packages/ui/src/Button.tsx", KindFile, false, 1)
	add("file:apps/web/src/features/x/y/z.ts", KindFile, false, 1)
	add("resource:Service/svc", KindResource, false, 2)
	add("file:../outside.go", KindFile, false, 1)
	add("weird-node-id", KindFile, false, 1)
	add("file:internal/new/new.go", KindFile, false, 0)

	// 超过 32 条连接验证封顶 + 变体合并；并带 removed edge
	for i := 0; i+1 < len(s.Nodes); i++ {
		s.Edges = append(s.Edges, Edge{From: s.Nodes[i].ID, To: s.Nodes[i+1].ID, Rel: RelSource})
	}
	for i := 0; i < 60; i++ {
		s.Edges = append(s.Edges, Edge{From: s.Nodes[i%len(s.Nodes)].ID, To: s.Nodes[(i+5)%len(s.Nodes)].ID, Rel: RelImport})
	}
	cmp := &ImpactCompare{
		PrevTaskID: "p", RiskBefore: Risk{Score: 10}, RiskAfter: s.Risk,
		AddedNodes:   []Node{{ID: "file:internal/new/new.go", Kind: KindFile, Label: "new.go"}},
		RemovedNodes: []Node{{ID: "file:internal/old/old.go", Kind: KindFile, Label: "old.go"}},
		RemovedEdges: []Edge{{From: "file:internal/a/a.go", To: "file:internal/old/old.go", Rel: RelImport}},
	}
	opts := ViewOpts{
		Compare: cmp,
		Findings: []domain.Finding{
			{File: "internal/a/a.go", Line: 3, Severity: "high", Comment: "高风险"},
			{File: "internal/a/a.go", Line: 4, Severity: "medium", Comment: "中风险"},
			{File: "internal/a/a.go", Line: 5, Severity: "low", Comment: "低风险"},
			{File: "internal/a/a.go", Line: 6, Severity: "low", Comment: "低风险2"},
		},
		History: map[string]storage.FindingFileHistory{"internal/a/a.go": {Total: 3, Suppressed: 1}},
	}
	ir, err := BuildArchifyIR(s, opts)
	if err != nil {
		t.Fatalf("BuildArchifyIR: %v", err)
	}
	if ir.Layout.Mode != "grid" || len(ir.Components) > archifyAggregateMaxGroups {
		t.Fatalf("聚合格局错误: layout=%+v comps=%d", ir.Layout, len(ir.Components))
	}
	if len(ir.Connections) > archifyAggregateMaxLinks {
		t.Fatalf("连接未封顶: %d", len(ir.Connections))
	}
	var foundA bool
	for _, c := range ir.Components {
		if c.ID == archifySanitizeID("grp_internal/a", map[string]int{}) {
			foundA = true
			for _, want := range []string{"模块聚合", "函数级变更", "历史意见", "审查意见"} {
				if !strings.Contains(c.Explanation, want) {
					t.Errorf("聚合说明缺 %q: %q", want, c.Explanation)
				}
			}
		}
		if c.ID == "grp_resources" && c.Type != "cloud" {
			t.Errorf("资源组类型应为 cloud: %+v", c)
		}
		if c.ID == "grp_internal/old" && c.Change != "removed" {
			t.Errorf("消失组应为 removed: %+v", c)
		}
		if c.ID == "grp_internal/new" && c.Change != "added" {
			t.Errorf("新增组应为 added: %+v", c)
		}
	}
	if !foundA {
		t.Fatalf("缺 internal/a 聚合组件: %+v", ir.Components)
	}

	// 全测试节点聚合 → external 类型；全资源节点聚合 → cloud 类型
	sTest := &Snapshot{Version: SnapshotVersion}
	for i := 0; i < 13; i++ {
		sTest.Nodes = append(sTest.Nodes, Node{
			ID: fmt.Sprintf("test:internal/t/f%d_test.go", i), Kind: KindTest,
			Label: fmt.Sprintf("t%d_test.go", i),
		})
	}
	irTest, err := BuildArchifyIR(sTest, ViewOpts{})
	if err != nil || len(irTest.Components) == 0 || irTest.Components[0].Type != "external" {
		t.Fatalf("全测试聚合类型错误: err=%v comps=%+v", err, irTest.Components)
	}
	sRes := &Snapshot{Version: SnapshotVersion}
	for i := 0; i < 13; i++ {
		sRes.Nodes = append(sRes.Nodes, Node{
			ID: fmt.Sprintf("resource:Service/s%d", i), Kind: KindResource, Label: fmt.Sprintf("s%d", i),
		})
	}
	irRes, err := BuildArchifyIR(sRes, ViewOpts{})
	if err != nil || len(irRes.Components) == 0 || irRes.Components[0].Type != "cloud" {
		t.Fatalf("全资源聚合类型错误: err=%v comps=%+v", err, irRes.Components)
	}
}
