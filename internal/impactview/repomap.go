// repomap.go —— 仓库级代码地图（v5.6.2，图谱可视化 D 项）：整仓目录依赖图。
//
// 与 PR 影响面（Build）共用 Snapshot 契约与 Archify IR/JSON 数据面，差异：
// Changed 为空、不做风险评分、粒度收敛到目录。Go 目录=包（import 聚合）；
// 词法面多语言依赖跨目录聚合（shell source 装载、py/js/ts/rust/jvm/c-family
// import/include、SQL 表血缘——源=scriptgraph 词法解析，覆盖面 langcap）。
// 封顶+Notes 纪律与 Build 一致，巨型仓输出"够看的地形图"而非完备数据集。

package impactview

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/oagentkit/textx/codeintel"
)

// 封顶：整仓图按"地形图"定位，超限截断+注明，不做无限展开。
const (
	MaxMapDirs     = 300  // 目录节点上限
	MaxMapEdges    = 1500 // 目录依赖边上限
	mapFileNodeCap = 24   // v6.1.4 小仓文件级展开的 Go 文件上限（超限不展开）
	mapExportCap   = 5    // 文件节点 Detail 导出符号清单上限
)

// repoMapBuilder 仓库地图写入器：目录/边去重 + 封顶截断标记（原函数内闭包
// 局部变量的等价迁移，写入顺序不变）。
type repoMapBuilder struct {
	s         *Snapshot
	edgeCount map[Edge]int
	truncated bool
}

// addDir 幂等加目录节点（cap MaxMapDirs；触顶丢弃时置截断标记，不静默）。
func (b *repoMapBuilder) addDir(d string) {
	if _, ok := dirNode(b.s, d); ok {
		return
	}
	if len(b.s.Nodes) >= MaxMapDirs {
		b.truncated = true
		return
	}
	label := d
	if label == "." {
		label = "(根)"
	}
	b.s.Nodes = append(b.s.Nodes, Node{ID: "pkg:" + d, Kind: KindPackage, Label: label, Detail: d})
}

// addEdge 幂等加目录依赖边（同向去重、自环剔除、cap MaxMapEdges 触顶记截断）。
// 端点未入图（节点触顶被丢弃）时不写边：悬挂边破坏「面无悬挂边」不变量（#335）。
func (b *repoMapBuilder) addEdge(rel, from, to string) bool {
	if from == to {
		return false
	}
	if _, ok := dirNode(b.s, from); !ok {
		return false
	}
	if _, ok := dirNode(b.s, to); !ok {
		return false
	}
	e := Edge{From: "pkg:" + from, To: "pkg:" + to, Rel: rel}
	if b.edgeCount[e] == 0 {
		if len(b.edgeCount) >= MaxMapEdges {
			b.truncated = true
			return false
		}
		b.s.Edges = append(b.s.Edges, e)
	}
	b.edgeCount[e]++
	return true
}

// BuildRepoMap 扫描工作副本产出整仓目录依赖图。永不报错：失败面由 Notes
// 与空图表达（与 Build 同纪律）。
func BuildRepoMap(dir string, timeout time.Duration) *Snapshot {
	start := time.Now()
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	deadline := start.Add(timeout)
	s := &Snapshot{
		Version:     SnapshotVersion,
		GeneratedAt: start.UTC(),
		Changed:     []string{},
		Risk: Risk{Level: RiskLow, Score: 0,
			Reasons: []string{"仓库全图（目录级）不做风险评分——评分语义属于变更影响面"}},
		Notes: []string{},
	}
	b := &repoMapBuilder{s: s, edgeCount: map[Edge]int{}}

	appendGoImportGraph(b, dir)
	appendScriptGraphEdges(b, dir, deadline)
	expandSmallRepoFiles(b, dir)
	finalizeRepoMap(s, b.truncated, start)
	return s
}

// appendGoImportGraph Go import 图（目录=包）+ 孤岛目录兜底入图。
func appendGoImportGraph(b *repoMapBuilder, dir string) {
	s := b.s
	if ws, trunc := scanWorkspace(dir); ws != nil {
		if trunc {
			s.Stats.Truncated = true
			s.Notes = append(s.Notes, "Go 文件超扫描上限，import 图可能不完整")
		}
		if len(ws.modules) == 0 {
			s.Notes = append(s.Notes, "未识别 go.mod，Go 包图缺失（非 Go 仓属正常）")
		}
		// 排序遍历（目录名）：map 随机序会让封顶后的保留集每轮不同（#335）。
		for _, fromDir := range slices.Sorted(maps.Keys(ws.imports)) {
			for _, imp := range ws.imports[fromDir] {
				b.addDir(fromDir)
				b.addDir(imp)
				b.addEdge(RelImport, fromDir, imp)
			}
		}
		// v6.1.3 孤岛目录兜底：有 Go 文件但零依赖边的目录也入图——单包仓/无跨包
		// import 的仓此前整图空 → 分享页 502「无可视化节点（空图）」（每个被审查
		// 的单包仓都产出死链分享页）。cap 感知触顶记截断；排序遍历保确定性。
		for _, d := range slices.Sorted(maps.Keys(ws.fileCount)) {
			if len(s.Nodes) >= MaxMapDirs {
				b.truncated = true
				s.Notes = append(s.Notes, "目录超封顶，孤岛目录未全量入图")
				break
			}
			b.addDir(d)
		}
		for _, d := range slices.Sorted(maps.Keys(ws.testFiles)) {
			if len(s.Nodes) >= MaxMapDirs {
				b.truncated = true
				s.Notes = append(s.Notes, "目录超封顶，孤岛目录未全量入图")
				break
			}
			b.addDir(d)
		}
	}
}

// appendScriptGraphEdges source/import 装载（文件对→目录对聚合：shell 与
// YAML/Helm 路径引用走 RelSource，py/js/ts/rust/jvm/c-family/Vue 走
// RelImport）+ SQL 表血缘目录对边。
func appendScriptGraphEdges(b *repoMapBuilder, dir string, deadline time.Time) {
	sg := scanScripts(dir, deadline)
	if sg == nil {
		return
	}
	indexReverse(sg) // sourcedBy/readsBy 反向索引由共享的 indexReverse 单源产出
	for _, target := range slices.Sorted(maps.Keys(sg.sourcedBy)) {
		td := relDir(target)
		files := append([]string(nil), sg.sourcedBy[target]...)
		slices.Sort(files) // 源文件列表排序：封顶时边集确定（indexReverse 遍历 map）
		for _, f := range files {
			rel := RelImport
			ext := strings.ToLower(filepath.Ext(f))
			if codeintel.HasExt(codeintel.ShellExts, ext) || codeintel.HasExt(yamlExts, ext) {
				// shell source 与 YAML/Helm 路径引用同为「文件装载」语义：
				// kustomize resources/patches 引用记 RelSource（2026-12-11 实弹
				// 校准——此前误记 RelImport）。
				rel = RelSource
			}
			b.addDir(relDir(f))
			b.addDir(td)
			b.addEdge(rel, relDir(f), td)
		}
	}
	// ---- SQL 表血缘（写方目录→读方目录聚合，多表合并为一条目录对边） ----
	writerKeys := slices.Sorted(maps.Keys(sg.byRel))
	for _, t := range slices.Sorted(maps.Keys(sg.readsBy)) {
		readers := append([]string(nil), sg.readsBy[t]...)
		slices.Sort(readers)
		for _, wk := range writerKeys {
			w := sg.byRel[wk]
			if !containsStr(w.writesTbl, t) {
				continue
			}
			for _, r := range readers {
				b.addDir(relDir(w.rel))
				b.addDir(relDir(r))
				b.addEdge(RelLineage, relDir(w.rel), relDir(r))
			}
		}
	}
	// P1-1（43 MR!23 实测）：非 Go 仓孤岛目录兜底（与 Go 侧 v6.1.3 同纪律）——
	// 许多 shell/py 仓用动态路径 source/import 导致静态解析零边，此前整图空 → /repos/map 502。
	// 有脚本/源码文件的目录均应入图（按目录名排序保证确定性，触顶记截断）。
	dirs := make([]string, 0, len(sg.byRel))
	seen := map[string]bool{}
	for rel := range sg.byRel {
		d := relDir(rel)
		if !seen[d] {
			seen[d] = true
			dirs = append(dirs, d)
		}
	}
	slices.Sort(dirs)
	for _, d := range dirs {
		if len(b.s.Nodes) >= MaxMapDirs {
			b.truncated = true
			b.s.Notes = append(b.s.Notes, "目录超封顶，非 Go 孤岛目录未全量入图")
			break
		}
		b.addDir(d)
	}
}

func collectSmallRepoGoFiles(dir string, limit int) []string {
	var goFiles []string
	// 外层错误恒弃：walkFn 逐项容错（err→nil），失败即降级面（文件节点
	// 少收集，目录级地图仍完整）——不阻断渲染（P2-10 口径）。
	_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if path != dir && isRepoSkipDir(d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() || !strings.HasSuffix(d.Name(), ".go") {
			return nil
		}
		rel, rerr := filepath.Rel(dir, path)
		if rerr != nil {
			return nil
		}
		goFiles = append(goFiles, rel)
		if len(goFiles) > limit {
			return filepath.SkipAll // cap-abort（合法用法：超限即止）
		}
		return nil
	})
	return goFiles
}

func isRepoSkipDir(name string) bool {
	switch name {
	case ".git", "vendor", "node_modules", ".zcode":
		return true
	default:
		return false
	}
}

func goFileExportsDetail(fset *token.FileSet, absPath string) string {
	f, err := parser.ParseFile(fset, absPath, nil, 0)
	if err != nil {
		return ""
	}
	var exports []string
	for _, decl := range f.Decls {
		switch dd := decl.(type) {
		case *ast.FuncDecl:
			if dd.Recv == nil && dd.Name.IsExported() {
				exports = append(exports, dd.Name.Name+"()")
			}
		case *ast.GenDecl:
			exports = appendGenDeclExports(exports, dd)
		}
	}
	if len(exports) > mapExportCap {
		exports = exports[:mapExportCap]
	}
	return strings.Join(exports, " ")
}

func appendGenDeclExports(exports []string, decl *ast.GenDecl) []string {
	for _, spec := range decl.Specs {
		switch ss := spec.(type) {
		case *ast.TypeSpec:
			if ss.Name.IsExported() {
				exports = append(exports, ss.Name.Name)
			}
		case *ast.ValueSpec:
			for _, nm := range ss.Names {
				if nm.IsExported() {
					exports = append(exports, nm.Name)
				}
			}
		}
	}
	return exports
}

// expandSmallRepoFiles v6.1.4 小仓文件级展开：目录节点 ≤3 且 Go 文件 ≤24 的
// 仓，文件节点入图（Detail=导出符号清单 cap5）；大仓不展开（目录级才是它的
// 地形图）。排除集与 scanWorkspace 同款（.git/vendor/node_modules/.zcode）。
func expandSmallRepoFiles(b *repoMapBuilder, dir string) {
	s := b.s
	if len(s.Nodes) == 0 || len(s.Nodes) > 3 {
		return
	}
	goFiles := collectSmallRepoGoFiles(dir, mapFileNodeCap)
	slices.Sort(goFiles)
	if len(goFiles) == 0 || len(goFiles) > mapFileNodeCap {
		return
	}
	fset := token.NewFileSet()
	for _, rel := range goFiles {
		pkgDir := relDir(rel)
		detail := goFileExportsDetail(fset, filepath.Join(dir, filepath.FromSlash(rel)))
		b.addDir(pkgDir)
		s.Nodes = append(s.Nodes, Node{ID: "file:" + rel, Kind: KindFile, Label: filepath.Base(rel), Detail: detail})
		s.Edges = append(s.Edges, Edge{From: "pkg:" + pkgDir, To: "file:" + rel, Rel: RelContains})
	}
}

// finalizeRepoMap 悬挂边裁剪 + 空图注明 + 节点/边确定化排序 + 汇总注记 +
// 截断标记 + 耗时。
func finalizeRepoMap(s *Snapshot, truncated bool, start time.Time) {
	// 悬挂边裁剪：端点必须同时在节点集内（#335：节点触顶丢弃后旧实现保留指向
	// 被丢节点的边，破坏「面无悬挂边」不变量）；裁剪发生即记截断。
	present := make(map[string]bool, len(s.Nodes))
	for _, n := range s.Nodes {
		present[n.ID] = true
	}
	kept := s.Edges[:0]
	for _, e := range s.Edges {
		if present[e.From] && present[e.To] {
			kept = append(kept, e)
		}
	}
	if len(kept) != len(s.Edges) {
		truncated = true
	}
	s.Edges = kept
	if len(s.Nodes) == 0 {
		s.Notes = append(s.Notes, "未扫描到 Go/词法面多语言（shell/py/js/ts/rust/jvm/c）/SQL 依赖，地图为空（纯文档/纯 yaml 仓？）")
		return
	}
	slices.SortFunc(s.Nodes, func(a, b Node) int { return strings.Compare(a.ID, b.ID) })
	slices.SortFunc(s.Edges, func(a, b Edge) int {
		if c := strings.Compare(a.From, b.From); c != 0 {
			return c
		}
		return strings.Compare(a.To, b.To)
	})
	s.Notes = append(s.Notes, "仓库全图（目录级）：节点 "+strconv.Itoa(len(s.Nodes))+
		"、依赖边 "+strconv.Itoa(len(s.Edges))+"（import/source/血缘聚合）")
	if truncated {
		s.Stats.Truncated = true
		s.Notes = append(s.Notes, "目录/边超封顶已截断（MaxMapDirs/MaxMapEdges）")
	}
	s.Stats.TookMS = time.Since(start).Milliseconds()
}

// dirNode 查目录节点是否已入图（O(n) 直查：节点≤300，无需索引）。
func dirNode(s *Snapshot, d string) (Node, bool) {
	id := "pkg:" + d
	for _, n := range s.Nodes {
		if n.ID == id {
			return n, true
		}
	}
	return Node{}, false
}

// relDir 文件相对路径 → 目录（根文件为 "."）。
func relDir(rel string) string {
	d := filepath.Dir(filepath.ToSlash(rel))
	if d == "/" || d == "" {
		return "."
	}
	return strings.TrimSuffix(d, "/")
}
