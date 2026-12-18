// mermaid_priority.go —— 评论影响图的节点选集（v2026-12-18）。

package impactview

import (
	"cmp"
	"slices"
	"strings"
)

// prioritizeMermaidNodes 评论图节点超限（MaxMermaidNodes）时的选集：
// 旧逻辑优先保留全部改动文件节点，39 文件 MR 会把 24 个槽位全占满，图上
// 只剩「改动文件清单」、零个受影响节点，失去影响面速览意义。
//
// 新纪律：优先保留存在于依赖边上的节点（改动源 + 受影响面），并为受影响
// 节点保留至少 max/3 的槽位；无可见边的孤立改动文件只在槽位有余时补入。
// 纯函数：不修改入参切片。
func prioritizeMermaidNodes(nodes []Node, edges []Edge, max int) []Node {
	if len(nodes) <= max {
		return nodes
	}
	inNodes := make(map[string]bool, len(nodes))
	for _, n := range nodes {
		inNodes[n.ID] = true
	}
	deg := make(map[string]int, len(nodes))
	for _, e := range edges {
		if inNodes[e.From] && inNodes[e.To] {
			deg[e.From]++
			deg[e.To]++
		}
	}
	weight := func(n Node) int {
		switch {
		case n.Changed && n.Kind == KindFile:
			return 0
		case n.Changed:
			return 1
		case n.Kind == KindPackage:
			return 2
		case n.Kind == KindTable:
			return 2
		case n.Kind == KindResource:
			return 2
		case n.Kind == KindTest:
			return 3
		default:
			return 4
		}
	}
	var connChanged, connAffected, isoChanged, rest []Node
	for _, n := range nodes {
		connected := deg[n.ID] > 0
		switch {
		case n.Changed && connected:
			connChanged = append(connChanged, n)
		case n.Changed:
			isoChanged = append(isoChanged, n)
		case connected:
			connAffected = append(connAffected, n)
		default:
			rest = append(rest, n)
		}
	}
	slices.SortStableFunc(connChanged, func(a, b Node) int {
		if c := cmp.Compare(weight(a), weight(b)); c != 0 {
			return c
		}
		if c := cmp.Compare(deg[b.ID], deg[a.ID]); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	slices.SortStableFunc(connAffected, func(a, b Node) int {
		if c := cmp.Compare(weight(a), weight(b)); c != 0 {
			return c
		}
		if c := cmp.Compare(a.Depth, b.Depth); c != 0 {
			return c
		}
		if c := cmp.Compare(deg[b.ID], deg[a.ID]); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	slices.SortFunc(isoChanged, func(a, b Node) int { return strings.Compare(a.ID, b.ID) })
	slices.SortStableFunc(rest, func(a, b Node) int {
		if c := cmp.Compare(weight(a), weight(b)); c != 0 {
			return c
		}
		if c := cmp.Compare(a.Depth, b.Depth); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})

	// 为受影响面保留槽位（至多 max/3），避免改动文件数 ≥ max 时 0 受影响节点
	reserve := len(connAffected)
	if reserve > max/3 {
		reserve = max / 3
	}
	picked := make([]Node, 0, max)
	pickedIDs := make(map[string]bool, max)
	add := func(n Node) {
		if len(picked) >= max || pickedIDs[n.ID] {
			return
		}
		pickedIDs[n.ID] = true
		picked = append(picked, n)
	}
	for _, n := range connChanged {
		if len(picked) >= max-reserve {
			break
		}
		add(n)
	}
	for _, n := range connAffected {
		add(n)
	}
	for _, n := range connChanged {
		add(n)
	}
	for _, list := range [][]Node{isoChanged, rest} {
		for _, n := range list {
			add(n)
		}
	}
	return picked
}
