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

type archifyMemberStats struct {
	changed        int
	allRemoved     bool
	allAdded       bool
	allResource    bool
	allTest        bool
	changedLabels  []string
	affectedLabels []string
	fileSet        map[string]bool
}

func collectArchifyMemberStats(members []Node, addedNodes, removedNodes map[string]bool) archifyMemberStats {
	st := archifyMemberStats{
		allRemoved:  len(members) > 0,
		allAdded:    len(members) > 0,
		allResource: true,
		allTest:     true,
		fileSet:     map[string]bool{},
	}
	for _, n := range members {
		if n.Changed || addedNodes[n.ID] || removedNodes[n.ID] {
			st.changed++
			if len(st.changedLabels) < 4 {
				st.changedLabels = append(st.changedLabels, archifyNodeShortFile(n))
			}
		} else if len(st.affectedLabels) < 4 {
			st.affectedLabels = append(st.affectedLabels, archifyNodeShortFile(n))
		}
		if !removedNodes[n.ID] {
			st.allRemoved = false
		}
		if !addedNodes[n.ID] {
			st.allAdded = false
		}
		st.allResource = st.allResource && n.Kind == KindResource
		st.allTest = st.allTest && n.Kind == KindTest
		if f := archifyNodeFile(n); f != "" {
			st.fileSet[f] = true
		}
	}
	return st
}

func archifyAggregateExplanation(members []Node, st archifyMemberStats, opts ViewOpts,
	findingByFile map[string][]domain.Finding, fdByFile map[string][]FuncDiff) []string {
	parts := make([]string, 0, 8)
	parts = append(parts, fmt.Sprintf("模块聚合 %d 节点（%d 改动）", len(members), st.changed))
	if len(st.changedLabels) > 0 {
		parts = append(parts, "改动："+strings.Join(st.changedLabels, "、"))
	}
	if len(st.affectedLabels) > 0 {
		extra := len(members) - st.changed
		seg := "受影响：" + strings.Join(st.affectedLabels, "、")
		if extra > len(st.affectedLabels) {
			seg += fmt.Sprintf("（等 %d 个）", extra)
		}
		parts = append(parts, seg)
	}
	return append(parts, archifyAggregateFileEvidence(sortedKeysOf(st.fileSet), opts, findingByFile, fdByFile)...)
}

func archifyAggregateFileEvidence(fileList []string, opts ViewOpts,
	findingByFile map[string][]domain.Finding, fdByFile map[string][]FuncDiff) []string {
	fdCount := 0
	fdNames := make([]string, 0, 4)
	histTotal, histSupp := 0, 0
	findingCount := 0
	findingLines := make([]string, 0, 3)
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
	var parts []string
	if fdCount > 0 {
		parts = append(parts, fmt.Sprintf("函数级变更 %d 条：%s", fdCount, strings.Join(fdNames, "、")))
	}
	if histTotal > 0 {
		parts = append(parts, archifyHistorySummary(histTotal, histSupp))
	}
	if findingCount > 0 {
		parts = append(parts, fmt.Sprintf("审查意见 %d 条", findingCount))
		parts = append(parts, findingLines...)
	}
	return parts
}

func archifyAggregateChange(allRemoved, allAdded bool, changed int) string {
	switch {
	case allRemoved:
		return "removed"
	case allAdded && changed > 0:
		return "added"
	case changed > 0:
		return "modified"
	default:
		return ""
	}
}

func archifyAggregatedComponent(id, key string, members []Node, opts ViewOpts,
	addedNodes, removedNodes map[string]bool, findingByFile map[string][]domain.Finding,
	fdByFile map[string][]FuncDiff, labelUsed map[string]int) ArchifyComponent {
	st := collectArchifyMemberStats(members, addedNodes, removedNodes)
	parts := archifyAggregateExplanation(members, st, opts, findingByFile, fdByFile)
	return ArchifyComponent{
		ID:          id,
		Type:        archifyAggregatedType(st.allResource, st.allTest),
		Label:       archifyTruncateRunes(archifyGroupLabel(key, labelUsed), 20),
		Sublabel:    archifyTruncateRunes(fmt.Sprintf("%d 改动 · %d 节点", st.changed, len(members)), archifyMaxLabelRunes),
		Tag:         "module",
		Explanation: archifyTruncateRunes(strings.Join(parts, "；"), archifyMaxExplanation),
		Emphasis:    st.changed > 0,
		Change:      archifyAggregateChange(st.allRemoved, st.allAdded, st.changed),
	}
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
