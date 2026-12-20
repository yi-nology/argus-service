// archify.go —— 影响面快照 → Archify Architecture JSON IR 适配（#230 / #226 Layer 3）。
//
// 定位：纯函数导出层，把 impactview.Snapshot（nodes/edges/packages/func_diffs/
// risk/coupling）与 ViewOpts（findings/compare/history/repo mode）映射为可通过
//  archify validate 的 Architecture IR（schema_version=1 / diagram_type=architecture），
// 供离线交互交付、前端导出与外部工具消费。既有 /tasks/:id/impact、/repos/map
// 与 PR 评论 Mermaid 三个出口零改动（本文件只读快照，不写不删既有渲染层）。
//
// 契约：组件 id 按 Archify 规则清洗（^[a-zA-Z][a-zA-Z0-9_-]*$）并去重；
// 组件/连接/卡片全部确定性排序，同输入同输出；快照节点为空且无 compare
// 消失节点时返回 ErrArchifyEmptySnapshot（Archify 要求 components 至少 1 个）。

package impactview

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/yi-nology/argus/internal/domain"
)

// Archify IR 常量（对照 archify/schemas/architecture.schema.json）。
const (
	// ArchifySchemaVersion Archify Architecture IR 版本（schema const=1）。
	ArchifySchemaVersion = 1
	archifyDiagramType   = "architecture"
	archifyTitleImpact   = "Argus 影响面架构图"
	archifyTitleRepoMap  = "Argus 仓库代码地图"
	archifyOutputImpact  = "argus-impact.architecture.html"
	archifyOutputRepoMap = "argus-repo-map.architecture.html"

	archifyMaxIDRunes       = 64
	archifyMaxLabelRunes    = 80
	archifyMaxExplanation   = 1200 // schema explanation maxLength
	archifyMaxCardItems     = 12
	archifyFindingTake      = 3
	archifyFindingLineRunes = 120
)

// ErrArchifyEmptySnapshot 空快照无法生成合法 IR（components minItems=1）。
var ErrArchifyEmptySnapshot = errors.New("impactview: 快照为空，无法生成 Archify Architecture IR")

// ArchifyIR Archify Architecture JSON IR（字段名/枚举对照 architecture schema）。
type ArchifyIR struct {
	SchemaVersion int                 `json:"schema_version"`
	DiagramType   string              `json:"diagram_type"`
	Meta          ArchifyMeta         `json:"meta"`
	Layout        ArchifyLayout       `json:"layout"`
	Components    []ArchifyComponent  `json:"components"`
	Connections   []ArchifyConnection `json:"connections,omitempty"`
	Boundaries    []ArchifyBoundary   `json:"boundaries,omitempty"`
	Cards         []ArchifyCard       `json:"cards,omitempty"`
}

// ArchifyMeta 标题/输出路径（output 为便携 POSIX 相对 .html 路径）。
type ArchifyMeta struct {
	Title    string `json:"title"`
	Subtitle string `json:"subtitle,omitempty"`
	Locale   string `json:"locale,omitempty"`
	Output   string `json:"output"`
}

// ArchifyLayout 自动布局（mode=auto）或网格布局（mode=grid，v2026-12-18：
// 模块聚合后给显式 row/col，避免 Archify 自动排布在大图上耗时失控）。
type ArchifyLayout struct {
	Mode   string `json:"mode"`
	Cols   int    `json:"cols,omitempty"`
	Origin []int  `json:"origin,omitempty"`
	GapX   int    `json:"gapX,omitempty"`
	GapY   int    `json:"gapY,omitempty"`
	CellW  int    `json:"cellW,omitempty"`
	CellH  int    `json:"cellH,omitempty"`
}

// ArchifyComponent 图组件（type 枚举：frontend|backend|database|cloud|security|
// messagebus|external；change 枚举：added|modified|removed|unchanged）。
type ArchifyComponent struct {
	ID          string `json:"id"`
	Type        string `json:"type"`
	Label       string `json:"label"`
	Sublabel    string `json:"sublabel,omitempty"`
	Tag         string `json:"tag,omitempty"`
	Explanation string `json:"explanation,omitempty"`
	Change      string `json:"change,omitempty"`
	Emphasis    bool   `json:"emphasis,omitempty"`
	Row         *int   `json:"row,omitempty"`
	Col         *int   `json:"col,omitempty"`
	Size        []int  `json:"size,omitempty"`
}

// ArchifyConnection 有向连接（from/to 必须引用已存在的组件 id）。
type ArchifyConnection struct {
	From    string `json:"from"`
	To      string `json:"to"`
	Label   string `json:"label,omitempty"`
	Variant string `json:"variant,omitempty"`
	Change  string `json:"change,omitempty"`
}

// ArchifyBoundary 区域边界（kind=region|security-group）。
type ArchifyBoundary struct {
	Kind  string   `json:"kind"`
	Label string   `json:"label"`
	Wraps []string `json:"wraps"`
}

// ArchifyCard 摘要卡片（风险/演化对比/意见/函数 diff 等）。
type ArchifyCard struct {
	Dot   string   `json:"dot"`
	Title string   `json:"title"`
	Items []string `json:"items"`
}

// BuildArchifyIR 把快照与视图选项映射为 Archify Architecture IR（纯函数，不改入参）。
func BuildArchifyIR(s *Snapshot, opts ViewOpts) (*ArchifyIR, error) {
	if s == nil {
		return nil, ErrArchifyEmptySnapshot
	}
	addedNodes, removedNodes, addedEdges, removedEdges := archifyCompareSets(opts.Compare)

	nodes := archifyCollectNodes(s, opts.Compare)
	if len(nodes) == 0 {
		return nil, ErrArchifyEmptySnapshot
	}
	if len(nodes) > archifyAggregateThreshold {
		return buildArchifyAggregated(s, opts, nodes, addedNodes, removedNodes, addedEdges, removedEdges), nil
	}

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
	pkgByPath := map[string]PkgImpact{}
	for _, p := range s.Packages {
		pkgByPath[p.Path] = p
	}

	usedIDs := map[string]int{}
	compID := make(map[string]string, len(nodes))
	comps := make([]ArchifyComponent, 0, len(nodes))
	changedIDs := make([]string, 0, len(nodes))
	for _, n := range nodes {
		id := archifySanitizeID(n.ID, usedIDs)
		compID[n.ID] = id
		comp := archifyComponent(n, id, opts, addedNodes, removedNodes, findingByFile, fdByFile, pkgByPath)
		comps = append(comps, comp)
		if n.Changed && !removedNodes[n.ID] {
			changedIDs = append(changedIDs, id)
		}
	}
	sort.SliceStable(comps, func(i, j int) bool { return comps[i].ID < comps[j].ID })

	conns := archifyConnections(s.Edges, opts.Compare, compID, addedEdges, removedEdges)
	sort.SliceStable(conns, func(i, j int) bool { return archifyConnLess(conns[i], conns[j]) })

	ir := &ArchifyIR{
		SchemaVersion: ArchifySchemaVersion,
		DiagramType:   archifyDiagramType,
		Meta:          archifyMeta(s, opts, len(comps), len(conns)),
		Layout:        ArchifyLayout{Mode: "auto"},
		Components:    comps,
		Connections:   conns,
		Boundaries:    archifyBoundaries(changedIDs),
		Cards:         archifyCards(s, opts, fs),
	}
	return ir, nil
}

// MarshalArchifyIR 生成确定性缩进 JSON（尾随换行；同输入同字节）。
func MarshalArchifyIR(s *Snapshot, opts ViewOpts) ([]byte, error) {
	ir, err := BuildArchifyIR(s, opts)
	if err != nil {
		return nil, err
	}
	b, err := json.MarshalIndent(ir, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}

func archifyCompareSets(cmp *ImpactCompare) (addedNodes, removedNodes map[string]bool, addedEdges, removedEdges map[Edge]bool) {
	addedNodes, removedNodes = map[string]bool{}, map[string]bool{}
	addedEdges, removedEdges = map[Edge]bool{}, map[Edge]bool{}
	if cmp == nil {
		return
	}
	for _, n := range cmp.AddedNodes {
		addedNodes[n.ID] = true
	}
	for _, n := range cmp.RemovedNodes {
		removedNodes[n.ID] = true
	}
	for _, e := range cmp.AddedEdges {
		addedEdges[e] = true
	}
	for _, e := range cmp.RemovedEdges {
		removedEdges[e] = true
	}
	return
}

func archifyCollectNodes(s *Snapshot, cmp *ImpactCompare) []Node {
	seen := map[string]bool{}
	out := make([]Node, 0, len(s.Nodes))
	for _, n := range s.Nodes {
		if n.ID == "" || seen[n.ID] {
			continue
		}
		seen[n.ID] = true
		out = append(out, n)
	}
	if cmp != nil {
		for _, n := range cmp.RemovedNodes {
			if n.ID == "" || seen[n.ID] {
				continue
			}
			seen[n.ID] = true
			out = append(out, n)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func archifyComponent(n Node, id string, opts ViewOpts, added, removed map[string]bool,
	findingByFile map[string][]domain.Finding, fdByFile map[string][]FuncDiff, pkgByPath map[string]PkgImpact) ArchifyComponent {
	kind := n.Kind
	if kind == "" {
		kind = "node"
	}
	label := archifyOneLine(n.Label)
	if label == "" {
		label = archifyOneLine(n.ID)
	}
	parts := archifyComponentExplanationParts(n, kind, opts, findingByFile, fdByFile, pkgByPath)
	return ArchifyComponent{
		ID:          id,
		Type:        archifyComponentType(kind),
		Label:       archifyTruncateRunes(label, archifyMaxLabelRunes),
		Sublabel:    archifyTruncateRunes(archifyComponentSublabel(kind, n, removed), archifyMaxLabelRunes),
		Tag:         kind,
		Explanation: archifyTruncateRunes(strings.Join(parts, "；"), archifyMaxExplanation),
		Emphasis:    (n.Changed && !removed[n.ID]) || added[n.ID],
		Change:      archifyChangeState(n.ID, n.Changed, added, removed),
	}
}

func archifyComponentSublabel(kind string, n Node, removed map[string]bool) string {
	sublabel := kind
	if n.Changed && !removed[n.ID] {
		sublabel += " · 改动源"
	}
	if n.Depth > 0 {
		sublabel += fmt.Sprintf(" · 深度 %d", n.Depth)
	}
	return sublabel
}

func archifyComponentExplanationParts(n Node, kind string, opts ViewOpts,
	findingByFile map[string][]domain.Finding, fdByFile map[string][]FuncDiff, pkgByPath map[string]PkgImpact) []string {
	parts := make([]string, 0, 4)
	if d := archifyOneLine(n.Detail); d != "" {
		parts = append(parts, d)
	}
	if kind == KindPackage {
		if seg := archifyPackageExplanation(n, pkgByPath); seg != "" {
			parts = append(parts, seg)
		}
	}
	if kind == KindFile {
		if file := strings.TrimPrefix(n.ID, "file:"); file != "" {
			parts = append(parts, archifyFileExplanationParts(file, opts, findingByFile, fdByFile)...)
		}
	}
	return parts
}

func archifyPackageExplanation(n Node, pkgByPath map[string]PkgImpact) string {
	p, ok := pkgByPath[strings.TrimPrefix(n.ID, "pkg:")]
	if !ok {
		return ""
	}
	seg := fmt.Sprintf("包：%d 文件 / %d 测试 / 暴露=%t / 深度=%d", p.Files, p.Tests, p.Exposed, p.Depth)
	if p.Direct {
		seg += " / 含直接改动"
	}
	return seg
}

func archifyFileExplanationParts(file string, opts ViewOpts,
	findingByFile map[string][]domain.Finding, fdByFile map[string][]FuncDiff) []string {
	var parts []string
	if seg := archifyFuncDiffSummary(fdByFile[file]); seg != "" {
		parts = append(parts, seg)
	}
	if h, ok := opts.History[file]; ok && h.Total > 0 {
		parts = append(parts, archifyHistorySummary(h.Total, h.Suppressed))
	}
	if list := findingByFile[file]; len(list) > 0 {
		parts = append(parts, fmt.Sprintf("审查意见 %d 条", len(list)))
		for i, f := range list {
			if i >= archifyFindingTake {
				break
			}
			parts = append(parts, archifyFindingLine(f))
		}
	}
	return parts
}

func archifyFuncDiffSummary(fds []FuncDiff) string {
	if len(fds) == 0 {
		return ""
	}
	names := make([]string, 0, len(fds))
	for _, fd := range fds {
		names = append(names, fd.Status+" "+fd.Name)
	}
	return fmt.Sprintf("函数级变更 %d 条：%s", len(fds), strings.Join(names, "、"))
}

func archifyHistorySummary(total, suppressed int) string {
	seg := fmt.Sprintf("历史意见 %d 次", total)
	if suppressed > 0 {
		seg += fmt.Sprintf("（人工抑制 %d）", suppressed)
	}
	return seg
}

func archifyChangeState(nodeID string, changed bool, added, removed map[string]bool) string {
	switch {
	case removed[nodeID]:
		return "removed"
	case added[nodeID]:
		return "added"
	case changed:
		return "modified"
	default:
		return ""
	}
}

func archifyComponentType(kind string) string {
	switch kind {
	case KindResource:
		return "cloud"
	case KindTest:
		return "external"
	default:
		return "backend"
	}
}
