// archify_view.go —— Archify IR 的连接/边界/元信息/摘要卡片映射（#230）。
//
// 由 BuildArchifyIR 调用的纯函数分片；拆文件只为守住 400 行阈值，语义无分层。

package impactview

import (
	"fmt"
	"sort"
	"strings"

	"github.com/yi-nology/argus/internal/domain"
)

func archifyConnections(edges []Edge, cmp *ImpactCompare, compID map[string]string,
	addedEdges, removedEdges map[Edge]bool) []ArchifyConnection {
	seen := map[string]bool{}
	out := make([]ArchifyConnection, 0, len(edges))
	add := func(e Edge, removedSide bool) {
		if e.From == e.To {
			return
		}
		from, okFrom := compID[e.From]
		to, okTo := compID[e.To]
		if !okFrom || !okTo {
			return
		}
		label := archifyOneLine(e.Rel)
		key := from + "|" + to + "|" + label
		if seen[key] {
			return
		}
		seen[key] = true
		c := ArchifyConnection{
			From:    from,
			To:      to,
			Label:   label,
			Variant: archifyVariant(e.Rel),
		}
		switch {
		case removedSide:
			c.Change = "removed"
		case addedEdges[e]:
			c.Change = "added"
		}
		out = append(out, c)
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
	sort.SliceStable(out, func(i, j int) bool { return archifyConnLess(out[i], out[j]) })
	return out
}

func archifyConnLess(a, b ArchifyConnection) bool {
	if a.From != b.From {
		return a.From < b.From
	}
	if a.To != b.To {
		return a.To < b.To
	}
	if a.Label != b.Label {
		return a.Label < b.Label
	}
	return a.Change < b.Change
}

func archifyVariant(rel string) string {
	switch rel {
	case RelCouple, RelTestOf:
		return "dashed"
	case RelDrift:
		return "security"
	default:
		return ""
	}
}

func archifyBoundaries(changedIDs []string) []ArchifyBoundary {
	if len(changedIDs) == 0 {
		return nil
	}
	ids := append([]string(nil), changedIDs...)
	sort.Strings(ids)
	return []ArchifyBoundary{{Kind: "region", Label: "改动源（本轮直接修改）", Wraps: ids}}
}

func archifyMeta(s *Snapshot, opts ViewOpts, nComp, nConn int) ArchifyMeta {
	title, output, subtitle := archifyTitleImpact, archifyOutputImpact, ""
	if opts.RepoMode {
		title, output = archifyTitleRepoMap, archifyOutputRepoMap
		subtitle = fmt.Sprintf("仓库代码地图 · 节点 %d · 边 %d", nComp, nConn)
	} else {
		level := s.Risk.Level
		if level == "" {
			level = "unknown"
		}
		subtitle = fmt.Sprintf("风险 %s（%d 分）· 改动 %d 文件 · 节点 %d · 边 %d",
			level, s.Risk.Score, len(s.Changed), nComp, nConn)
	}
	return ArchifyMeta{Title: title, Subtitle: subtitle, Locale: "zh-CN", Output: output}
}

func archifyCards(s *Snapshot, opts ViewOpts, fs []domain.Finding) []ArchifyCard {
	cards := make([]ArchifyCard, 0, 8)
	cards = append(cards, archifyRiskCard(s.Risk))
	if c := archifyCompareCard(opts.Compare); c != nil {
		cards = append(cards, *c)
	}
	if len(fs) > 0 {
		items := make([]string, 0, len(fs))
		for _, f := range fs {
			items = append(items, archifyTruncateRunes(archifyFindingLine(f), archifyFindingLineRunes))
		}
		cards = append(cards, ArchifyCard{Dot: "rose", Title: fmt.Sprintf("审查意见（%d）", len(fs)), Items: archifyCapItems(items)})
	}
	if len(s.FuncDiffs) > 0 {
		items := make([]string, 0, len(s.FuncDiffs))
		for _, fd := range s.FuncDiffs {
			items = append(items, fmt.Sprintf("%s %s · %s", fd.Status, fd.Name, fd.File))
		}
		cards = append(cards, ArchifyCard{Dot: "violet", Title: fmt.Sprintf("函数级变更（%d）", len(s.FuncDiffs)), Items: archifyCapItems(items)})
	}
	if len(s.Coupling) > 0 {
		items := make([]string, 0, len(s.Coupling))
		for _, c := range s.Coupling {
			items = append(items, fmt.Sprintf("%s ↔ %s ×%d", c.File, c.Other, c.Count))
		}
		cards = append(cards, ArchifyCard{Dot: "cyan", Title: "历史共变 Top", Items: archifyCapItems(items)})
	}
	if len(opts.History) > 0 {
		files := make([]string, 0, len(opts.History))
		for f := range opts.History {
			files = append(files, f)
		}
		sort.Strings(files)
		items := make([]string, 0, len(files))
		for _, f := range files {
			h := opts.History[f]
			item := fmt.Sprintf("%s: total=%d", f, h.Total)
			if h.Suppressed > 0 {
				item += fmt.Sprintf(" suppressed=%d", h.Suppressed)
			}
			items = append(items, item)
		}
		cards = append(cards, ArchifyCard{Dot: "orange", Title: "惯犯文件热力", Items: archifyCapItems(items)})
	}
	if len(s.Stack) > 0 {
		cards = append(cards, ArchifyCard{Dot: "slate", Title: "技术栈画像", Items: []string{strings.Join(s.Stack, " / ")}})
	}
	if len(s.Notes) > 0 {
		cards = append(cards, ArchifyCard{Dot: "amber", Title: "降级/截断注明", Items: archifyCapItems(s.Notes)})
	}
	return cards
}

func archifyRiskCard(r Risk) ArchifyCard {
	dot := "slate"
	switch r.Level {
	case RiskLow:
		dot = "emerald"
	case RiskMedium:
		dot = "amber"
	case RiskHigh:
		dot = "rose"
	}
	level := r.Level
	if level == "" {
		level = "unknown"
	}
	items := []string{fmt.Sprintf("level=%s score=%d", level, r.Score)}
	items = append(items, r.Reasons...)
	return ArchifyCard{Dot: dot, Title: "风险评分", Items: archifyCapItems(items)}
}

func archifyCompareCard(cmp *ImpactCompare) *ArchifyCard {
	if cmp == nil {
		return nil
	}
	delta := cmp.RiskAfter.Score - cmp.RiskBefore.Score
	items := []string{
		fmt.Sprintf("风险分 %d→%d（Δ%+d）", cmp.RiskBefore.Score, cmp.RiskAfter.Score, delta),
		fmt.Sprintf("节点 %d→%d · 边 %d→%d", cmp.PrevNodes, cmp.CurNodes, cmp.PrevEdges, cmp.CurEdges),
		fmt.Sprintf("新增波及 %d · 移除波及 %d", len(cmp.AddedNodes), len(cmp.RemovedNodes)),
		fmt.Sprintf("新增函数级变更 %d · 已恢复 %d", len(cmp.NewFuncDiffs), len(cmp.ResolvedFuncDiffs)),
		fmt.Sprintf("边变化 +%d / -%d", len(cmp.AddedEdges), len(cmp.RemovedEdges)),
	}
	if cmp.PrevTaskID != "" {
		items = append(items, "上一轮任务 "+cmp.PrevTaskID)
	}
	return &ArchifyCard{Dot: "violet", Title: "与上一轮对比", Items: archifyCapItems(items)}
}
