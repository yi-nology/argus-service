package impactview

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"
)

// TestBuildArchifyIRAggregatesLargeGraphs 大快照走模块聚合 + grid 布局投影：
// 组件/连接有界、row/col/size 显式（跳过 Archify 自动布局）、明细留在说明。
func TestBuildArchifyIRAggregatesLargeGraphs(t *testing.T) {
	s := &Snapshot{
		Version: SnapshotVersion,
		Risk:    Risk{Level: RiskMedium, Score: 33, Reasons: []string{"改动 14 文件"}},
		Changed: []string{"internal/a/f1.go", "packages/ui/src/Button.tsx"},
	}
	dirs := []string{
		"internal/a", "internal/b", "internal/c", "packages/ui",
		"apps/web/src/features/x/y", "apps/web/src/views/z",
	}
	for i := 0; i < 26; i++ {
		dir := dirs[i%len(dirs)]
		changed := i < 2
		file := dir + "/f" + strconv.Itoa(i) + ".go"
		s.Nodes = append(s.Nodes, Node{
			ID:      "file:" + file,
			Kind:    KindFile,
			Label:   file,
			Changed: changed,
			Depth:   i % 3,
		})
	}
	for i := 0; i+1 < len(s.Nodes); i++ {
		s.Edges = append(s.Edges, Edge{From: s.Nodes[i].ID, To: s.Nodes[i+1].ID, Rel: RelSource})
	}
	// 超限连接：补一轮跨组边，验证连接封顶
	for i := 0; i < 20; i++ {
		s.Edges = append(s.Edges, Edge{From: s.Nodes[i].ID, To: s.Nodes[(i+7)%len(s.Nodes)].ID, Rel: RelSource})
	}
	ir, err := BuildArchifyIR(s, ViewOpts{})
	if err != nil {
		t.Fatalf("BuildArchifyIR: %v", err)
	}
	if ir.Layout.Mode != "grid" || ir.Layout.Cols < 1 {
		t.Fatalf("大快照应使用 grid 布局: %+v", ir.Layout)
	}
	if len(ir.Components) > archifyAggregateMaxGroups {
		t.Fatalf("聚合组件超上限: %d", len(ir.Components))
	}
	if len(ir.Connections) > archifyAggregateMaxLinks {
		t.Fatalf("聚合连接超上限: %d", len(ir.Connections))
	}
	for _, c := range ir.Components {
		if c.Row == nil || c.Col == nil || len(c.Size) != 2 {
			t.Fatalf("grid 组件缺 row/col/size: %+v", c)
		}
		if c.Change != "" && c.Change != "modified" && c.Change != "added" && c.Change != "removed" {
			t.Fatalf("非法 change: %+v", c)
		}
	}
	if !strings.Contains(ir.Components[0].Explanation, "模块聚合") {
		t.Fatalf("组件说明缺聚合明细: %+v", ir.Components[0])
	}
	foundAggCard := false
	for _, c := range ir.Cards {
		if c.Title == "架构图聚合" {
			foundAggCard = true
		}
	}
	if !foundAggCard {
		t.Fatalf("缺架构图聚合说明卡: %+v", ir.Cards)
	}
	// 聚合 grid 视图中改动源以 change/emphasis 着色表达，不再画跨格 boundary
	// （grid 下零散改动格的外包矩形会包进非成员而被 Archify 判非法）。
	if len(ir.Boundaries) != 0 {
		t.Fatalf("聚合视图不应带网格边界: %+v", ir.Boundaries)
	}
	raw, err := MarshalArchifyIR(s, ViewOpts{})
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	layout, _ := m["layout"].(map[string]any)
	if layout["mode"] != "grid" || layout["cols"] == nil {
		t.Fatalf("序列化布局缺 grid 字段: %v", layout)
	}
}
