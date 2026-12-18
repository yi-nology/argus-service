// archify_aggregate_view.go —— 架构图模块聚合的组件/连接映射辅助（v2026-12-18）。

package impactview

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"github.com/yi-nology/argus/internal/domain"
)

func archifyParentGroup(g string) string {
	if g == "." || g == "" || g == "resources" {
		return g
	}
	parent := filepath.ToSlash(filepath.Dir(g))
	if parent == "." || parent == "" {
		return "."
	}
	return parent
}

func archifyAggregatedComponent(id, key string, members []Node, opts ViewOpts,
	addedNodes, removedNodes map[string]bool, findingByFile map[string][]domain.Finding,
	fdByFile map[string][]FuncDiff, labelUsed map[string]int) ArchifyComponent {
	changed := 0
	allRemoved, allAdded := len(members) > 0, len(members) > 0
	allResource, allTest := true, true
	changedLabels := make([]string, 0, 4)
	affectedLabels := make([]string, 0, 4)
	fileSet := map[string]bool{}
	for _, n := range members {
		if n.Changed || addedNodes[n.ID] || removedNodes[n.ID] {
			changed++
			if len(changedLabels) < 4 {
				changedLabels = append(changedLabels, archifyNodeShortFile(n))
			}
		} else if len(affectedLabels) < 4 {
			affectedLabels = append(affectedLabels, archifyNodeShortFile(n))
		}
		if !removedNodes[n.ID] {
			allRemoved = false
		}
		if !addedNodes[n.ID] {
			allAdded = false
		}
		allResource = allResource && n.Kind == KindResource
		allTest = allTest && n.Kind == KindTest
		if f := archifyNodeFile(n); f != "" {
			fileSet[f] = true
		}
	}
	label := archifyGroupLabel(key, labelUsed)
	parts := make([]string, 0, 8)
	parts = append(parts, fmt.Sprintf("模块聚合 %d 节点（%d 改动）", len(members), changed))
	if len(changedLabels) > 0 {
		parts = append(parts, "改动："+strings.Join(changedLabels, "、"))
	}
	if len(affectedLabels) > 0 {
		extra := len(members) - changed
		seg := "受影响：" + strings.Join(affectedLabels, "、")
		if extra > len(affectedLabels) {
			seg += fmt.Sprintf("（等 %d 个）", extra)
		}
		parts = append(parts, seg)
	}
	// 函数级 diff / 历史意见 / 审查意见按文件归属聚合
	fdCount := 0
	fdNames := make([]string, 0, 4)
	histTotal, histSupp := 0, 0
	findingCount := 0
	findingLines := make([]string, 0, 3)
	fileList := sortedKeysOf(fileSet)
	for _, f := range fileList {
		for _, fd := range fdByFile[f] {
			fdCount++
			if len(fdNames) < 4 {
				fdNames = append(fdNames, fd.Status+" "+fd.Name)
			}
		}
		if h, ok := opts.History[f]; ok && h.Total > 0 {
			histTotal += h.Total
			histSupp += h.Suppressed
		}
		for _, fnd := range findingByFile[f] {
			findingCount++
			if len(findingLines) < 3 {
				findingLines = append(findingLines, archifyFindingLine(fnd))
			}
		}
	}
	if fdCount > 0 {
		parts = append(parts, fmt.Sprintf("函数级变更 %d 条：%s", fdCount, strings.Join(fdNames, "、")))
	}
	if histTotal > 0 {
		seg := fmt.Sprintf("历史意见 %d 次", histTotal)
		if histSupp > 0 {
			seg += fmt.Sprintf("（人工抑制 %d）", histSupp)
		}
		parts = append(parts, seg)
	}
	if findingCount > 0 {
		parts = append(parts, fmt.Sprintf("审查意见 %d 条", findingCount))
		parts = append(parts, findingLines...)
	}
	comp := ArchifyComponent{
		ID:          id,
		Type:        archifyAggregatedType(allResource, allTest),
		Label:       archifyTruncateRunes(label, 20),
		Sublabel:    archifyTruncateRunes(fmt.Sprintf("%d 改动 · %d 节点", changed, len(members)), archifyMaxLabelRunes),
		Tag:         "module",
		Explanation: archifyTruncateRunes(strings.Join(parts, "；"), archifyMaxExplanation),
		Emphasis:    changed > 0,
	}
	switch {
	case allRemoved:
		comp.Change = "removed"
	case allAdded && changed > 0:
		comp.Change = "added"
	case changed > 0:
		comp.Change = "modified"
	}
	return comp
}

func archifyAggregatedType(allResource, allTest bool) string {
	switch {
	case allResource:
		return "cloud"
	case allTest:
		return "external"
	default:
		return "backend"
	}
}

func archifyNodeFile(n Node) string {
	switch {
	case strings.HasPrefix(n.ID, "file:"):
		return strings.TrimPrefix(n.ID, "file:")
	case strings.HasPrefix(n.ID, "sym:"):
		rest := strings.TrimPrefix(n.ID, "sym:")
		if i := strings.Index(rest, ":"); i >= 0 {
			return rest[:i]
		}
	case strings.HasPrefix(n.ID, "test:"):
		return strings.TrimPrefix(n.ID, "test:")
	}
	return ""
}

func archifyNodeShortFile(n Node) string {
	if f := archifyNodeFile(n); f != "" {
		return archifyOneLine(f)
	}
	if n.Label != "" {
		return archifyOneLine(n.Label)
	}
	return archifyOneLine(n.ID)
}

func archifyGroupLabel(key string, used map[string]int) string {
	if key == "." {
		return "root"
	}
	if key == "resources" {
		return "resources"
	}
	segs := strings.Split(key, "/")
	label := key
	if len(segs) > 2 {
		label = strings.Join(segs[len(segs)-2:], "/")
	}
	if used[label] > 0 {
		if len(segs) >= 2 {
			label = strings.Join(segs, "/")
		} else {
			label = key
		}
	}
	used[label]++
	return label
}

func sortedKeysOf(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func archifyAggregatedConnections(edges []Edge, cmp *ImpactCompare, nodeComp map[string]string,
	addedEdges, removedEdges map[Edge]bool, changedComps map[string]bool) []ArchifyConnection {
	type accConn struct {
		from, to string
		variant  string
		added    bool
		removed  bool
	}
	byKey := map[string]*accConn{}
	add := func(e Edge, removedSide bool) {
		from, okFrom := nodeComp[e.From]
		to, okTo := nodeComp[e.To]
		if !okFrom || !okTo || from == to {
			return
		}
		key := from + "|" + to
		ac := byKey[key]
		if ac == nil {
			ac = &accConn{from: from, to: to}
			byKey[key] = ac
		}
		if v := archifyVariant(e.Rel); v != "" && (ac.variant == "" || v == "security") {
			ac.variant = v
		}
		if removedSide {
			ac.removed = true
		} else if addedEdges[e] {
			ac.added = true
		}
	}
	for _, e := range edges {
		add(e, false)
	}
	if cmp != nil {
		for _, e := range cmp.RemovedEdges {
			if !removedEdges[e] {
				continue
			}
			add(e, true)
		}
	}
	out := make([]ArchifyConnection, 0, len(byKey))
	for _, ac := range byKey {
		c := ArchifyConnection{From: ac.from, To: ac.to, Variant: ac.variant}
		switch {
		case ac.removed:
			c.Change = "removed"
		case ac.added:
			c.Change = "added"
		}
		out = append(out, c)
	}
	sort.SliceStable(out, func(i, j int) bool { return archifyConnLess(out[i], out[j]) })
	if len(out) > archifyAggregateMaxLinks {
		// 预算截断：优先保留触及改动模块的连接，再按确定性序补足
		sort.SliceStable(out, func(i, j int) bool {
			ci := changedComps[out[i].From] || changedComps[out[i].To]
			cj := changedComps[out[j].From] || changedComps[out[j].To]
			if ci != cj {
				return ci
			}
			return archifyConnLess(out[i], out[j])
		})
		out = out[:archifyAggregateMaxLinks]
		sort.SliceStable(out, func(i, j int) bool { return archifyConnLess(out[i], out[j]) })
	}
	return out
}
