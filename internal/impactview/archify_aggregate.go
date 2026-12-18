// archify_aggregate.go —— 大快照 → Archify IR 的模块聚合投影（v2026-12-18）。
//
// Archify 的 Architecture 渲染器面向「人工编排的架构图」（十余节点级）；直接
// 喂几十上百节点的文件级影响图会让其自动布局/走线求解耗时失控（MR!898 80 节点
// >90s，远超渲染超时）。本层在节点数超过阈值时按目录/模块自适应聚合为 ≤16
// 个组件 + ≤32 条连接，并给显式 grid row/col/size 跳过 Archify 自动布局；
// 全量节点仍保留在 Snapshot/JSON/MCP/评论 Mermaid 中，聚合组件 explanation
// 里保留代表文件/函数 diff/意见明细。

package impactview

import (
	"fmt"
	"math"
	"path/filepath"
	"sort"
	"strings"

	"github.com/yi-nology/argus/internal/domain"
)

const (
	archifyAggregateThreshold = 12 // 超过即走模块聚合投影
	archifyAggregateMaxGroups = 16 // 聚合后组件上限（Archify 渲染预算）
	archifyAggregateMaxLinks  = 32 // 聚合后连接上限
	archifyGridCellW          = 200
	archifyGridCellH          = 72
	archifyGridGapX           = 120
	archifyGridGapY           = 100
)

func buildArchifyAggregated(s *Snapshot, opts ViewOpts, nodes []Node,
	addedNodes, removedNodes map[string]bool, addedEdges, removedEdges map[Edge]bool) *ArchifyIR {
	fs := archifySortFindings(opts.Findings)
	findingByFile := map[string][]domain.Finding{}
	for _, f := range fs {
		if f.File != "" {
			findingByFile[f.File] = append(findingByFile[f.File], f)
		}
	}
	fdByFile := map[string][]FuncDiff{}
	for _, fd := range s.FuncDiffs {
		fdByFile[fd.File] = append(fdByFile[fd.File], fd)
	}

	groupOf := archifyGroupNodes(nodes, archifyAggregateMaxGroups)
	type groupAcc struct {
		key     string
		members []Node
	}
	accs := map[string]*groupAcc{}
	for _, n := range nodes {
		k := groupOf[n.ID]
		a := accs[k]
		if a == nil {
			a = &groupAcc{key: k}
			accs[k] = a
		}
		a.members = append(a.members, n)
	}
	keys := make([]string, 0, len(accs))
	for k := range accs {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	usedIDs := map[string]int{}
	groupID := make(map[string]string, len(keys))
	nodeComp := make(map[string]string, len(nodes))
	labelUsed := map[string]int{}
	comps := make([]ArchifyComponent, 0, len(keys))
	changedComps := map[string]bool{}
	for _, k := range keys {
		gid := archifySanitizeID("grp_"+k, usedIDs)
		groupID[k] = gid
		a := accs[k]
		for _, n := range a.members {
			nodeComp[n.ID] = gid
		}
		comp := archifyAggregatedComponent(gid, k, a.members, opts, addedNodes, removedNodes,
			findingByFile, fdByFile, labelUsed)
		comps = append(comps, comp)
		if comp.Change == "modified" || comp.Change == "added" {
			changedComps[gid] = true
		}
	}
	sort.SliceStable(comps, func(i, j int) bool { return comps[i].ID < comps[j].ID })

	nComp := len(comps)
	cols := int(math.Ceil(math.Sqrt(float64(nComp))))
	if cols < 1 {
		cols = 1
	}
	for i := range comps {
		row, col := i/cols, i%cols
		comps[i].Row = &row
		comps[i].Col = &col
		comps[i].Size = []int{archifyGridCellW, archifyGridCellH}
	}
	layout := ArchifyLayout{
		Mode: "grid", Cols: cols, Origin: []int{60, 80},
		GapX: archifyGridGapX, GapY: archifyGridGapY,
		CellW: archifyGridCellW, CellH: archifyGridCellH,
	}

	conns := archifyAggregatedConnections(s.Edges, opts.Compare, nodeComp, addedEdges, removedEdges, changedComps)

	cards := archifyCards(s, opts, fs)
	cards = append(cards, ArchifyCard{
		Dot: "slate", Title: "架构图聚合",
		Items: []string{fmt.Sprintf("模块聚合展示 %d 组件 / %d 连接（快照 %d 节点 / %d 边，明细见组件说明与交互面板）",
			nComp, len(conns), len(nodes), len(s.Edges))},
	})
	return &ArchifyIR{
		SchemaVersion: ArchifySchemaVersion,
		DiagramType:   archifyDiagramType,
		Meta:          archifyMeta(s, opts, nComp, len(conns)),
		Layout:        layout,
		Components:    comps,
		Connections:   conns,
		Cards:         cards,
	}
}

// archifyGroupNodes 给每个节点映射到目录组 key；组数超 target 时从最深组
// 起逐个上提父目录（精细保留叶目录，避免一刀切全并到粗粒度模块）。
func archifyGroupNodes(nodes []Node, target int) map[string]string {
	out := make(map[string]string, len(nodes))
	for _, n := range nodes {
		out[n.ID] = archifyGroupKey(n.ID)
	}
	for range 128 {
		counts := map[string]int{}
		for _, g := range out {
			counts[g]++
		}
		if len(counts) <= target {
			break
		}
		best, bestDepth := "", -1
		for g := range counts {
			if g == "." || g == "resources" {
				continue
			}
			d := strings.Count(g, "/")
			if d > bestDepth || (d == bestDepth && g > best) {
				bestDepth, best = d, g
			}
		}
		if best == "" {
			break
		}
		parent := archifyParentGroup(best)
		if parent == best {
			break
		}
		for id, g := range out {
			if g == best {
				out[id] = parent
			}
		}
	}
	return out
}

func archifyGroupKey(id string) string {
	switch {
	case strings.HasPrefix(id, "resource:"):
		return "resources"
	case strings.HasPrefix(id, "sym:"):
		rest := strings.TrimPrefix(id, "sym:")
		if i := strings.Index(rest, ":"); i >= 0 {
			rest = rest[:i]
		}
		return archifyDirOf(filepath.Dir(rest))
	case strings.HasPrefix(id, "file:"):
		return archifyDirOf(filepath.Dir(strings.TrimPrefix(id, "file:")))
	case strings.HasPrefix(id, "pkg:"):
		return archifyDirOf(strings.TrimPrefix(id, "pkg:"))
	case strings.HasPrefix(id, "test:"):
		return archifyDirOf(filepath.Dir(strings.TrimPrefix(id, "test:")))
	default:
		return "."
	}
}

func archifyDirOf(p string) string {
	d := filepath.ToSlash(filepath.Clean(p))
	if d == "." || d == "" || d == "/" || strings.HasPrefix(d, "..") {
		return "."
	}
	return d
}
