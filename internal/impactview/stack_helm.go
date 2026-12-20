package impactview

import (
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
)

// detectStack 技术栈画像（#222）：按仓库特征文件产出多标签（Helm/kustomize/
// Docker/Docker Compose/Node/Python/Java/Shell/Go）。只扫路径名，不读大文件。
func detectStack(dir string) []string {
	if dir == "" {
		return nil
	}
	set := map[string]bool{}
	_ = filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", "vendor", "node_modules", ".zcode":
				return filepath.SkipDir
			}
			return nil
		}
		name := d.Name()
		switch {
		case name == "Chart.yaml":
			set["Helm"] = true
		case name == "kustomization.yaml" || name == "kustomization.yml":
			set["kustomize"] = true
		case name == "Dockerfile" || strings.HasPrefix(name, "Dockerfile."):
			set["Docker"] = true
		case strings.HasPrefix(name, "docker-compose") && (strings.HasSuffix(name, ".yaml") || strings.HasSuffix(name, ".yml")):
			set["Docker Compose"] = true
		case name == "package.json":
			set["Node/JS"] = true
		case name == "pyproject.toml" || name == "setup.py" || name == "requirements.txt":
			set["Python"] = true
		case name == "pom.xml" || name == "build.gradle":
			set["Java"] = true
		case name == "go.mod":
			set["Go"] = true
		case strings.HasSuffix(name, ".sh"):
			set["Shell"] = true
		}
		return nil
	})
	if len(set) == 0 {
		return nil
	}
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

const maxActiveYAMLResources = 80

type yamlResDef struct {
	id    string
	kind  string
	name  string
	files []string
}

type yamlSemanticIndex struct {
	resByID   map[string]*yamlResDef
	nameToRes map[string][]string
	resOrder  []string
	outRefs   map[string]map[string]bool
	inRefs    map[string]map[string]bool
}

func yamlResIDOf(sf *scriptFile) string {
	if sf.resKind == "" || sf.resName == "" {
		return ""
	}
	return "resource:" + sf.resKind + "/" + sf.resName
}

func collectChangedYAMLDirs(changed []string, sg *scriptGraph) map[string]bool {
	dirs := map[string]bool{}
	for _, c := range changed {
		if _, ok := sg.byRel[c]; !ok {
			continue
		}
		switch strings.ToLower(filepath.Ext(c)) {
		case ".yaml", ".yml", ".tpl":
			dirs[filepath.ToSlash(filepath.Dir(c))] = true
		}
	}
	return dirs
}

func buildYAMLSemanticIndex(sg *scriptGraph) *yamlSemanticIndex {
	idx := &yamlSemanticIndex{
		resByID:   map[string]*yamlResDef{},
		nameToRes: map[string][]string{},
		outRefs:   map[string]map[string]bool{},
		inRefs:    map[string]map[string]bool{},
	}
	for rel, sf := range sg.byRel {
		rid := yamlResIDOf(sf)
		if rid == "" {
			continue
		}
		rd := idx.resByID[rid]
		if rd == nil {
			rd = &yamlResDef{id: rid, kind: sf.resKind, name: sf.resName}
			idx.resByID[rid] = rd
			idx.nameToRes[sf.resName] = append(idx.nameToRes[sf.resName], rid)
			idx.resOrder = append(idx.resOrder, rid)
		}
		rd.files = appendUnique(rd.files, rel)
	}
	sort.Strings(idx.resOrder)
	for _, sf := range sg.byRel {
		rid := yamlResIDOf(sf)
		if rid == "" || idx.resByID[rid] == nil {
			continue
		}
		for _, name := range sf.refNames {
			for _, tid := range idx.nameToRes[name] {
				if tid == rid || idx.resByID[tid] == nil {
					continue
				}
				if idx.outRefs[rid] == nil {
					idx.outRefs[rid] = map[string]bool{}
				}
				if idx.inRefs[tid] == nil {
					idx.inRefs[tid] = map[string]bool{}
				}
				idx.outRefs[rid][tid] = true
				idx.inRefs[tid][rid] = true
			}
		}
	}
	return idx
}

func (idx *yamlSemanticIndex) activeResources(k *scriptLayerSink, changed, changedYAMLDirs map[string]bool) map[string]bool {
	active := map[string]bool{}
	var queue []string
	for _, rid := range idx.resOrder {
		rd := idx.resByID[rid]
		for _, f := range rd.files {
			if changed[f] || changedYAMLDirs[filepath.ToSlash(filepath.Dir(f))] {
				active[rid] = true
				queue = append(queue, rid)
				break
			}
		}
	}
	for depth := 0; depth < 2 && len(queue) > 0; depth++ {
		var next []string
		for _, rid := range queue {
			for _, tid := range idx.sortedNeighbors(rid) {
				if active[tid] || idx.resByID[tid] == nil {
					continue
				}
				if len(active) >= maxActiveYAMLResources {
					k.truncated = true
					break
				}
				active[tid] = true
				next = append(next, tid)
			}
		}
		queue = next
	}
	return active
}

func (idx *yamlSemanticIndex) sortedNeighbors(rid string) []string {
	nbs := make([]string, 0, len(idx.outRefs[rid])+len(idx.inRefs[rid]))
	for tid := range idx.outRefs[rid] {
		nbs = append(nbs, tid)
	}
	for tid := range idx.inRefs[rid] {
		nbs = append(nbs, tid)
	}
	slices.Sort(nbs)
	return nbs
}

func (idx *yamlSemanticIndex) activeFiles(activeRes, changed, changedYAMLDirs map[string]bool, sg *scriptGraph) map[string]bool {
	files := map[string]bool{}
	for _, rid := range idx.resOrder {
		if !activeRes[rid] {
			continue
		}
		for _, f := range idx.resByID[rid].files {
			files[f] = true
		}
	}
	for c := range changed {
		if _, ok := sg.byRel[c]; ok && changedYAMLDirs[filepath.ToSlash(filepath.Dir(c))] {
			files[c] = true
		}
	}
	return files
}

func (idx *yamlSemanticIndex) emitResources(k *scriptLayerSink, activeRes map[string]bool, addFile func(string)) int {
	semEdges := 0
	for _, rid := range idx.resOrder {
		if !activeRes[rid] {
			continue
		}
		rd := idx.resByID[rid]
		sort.Strings(rd.files)
		detail := strings.Join(rd.files, ", ")
		if len(rd.files) > 1 {
			detail = "并行定义 " + strconvItoa(len(rd.files)) + " 处: " + detail
		}
		k.addNode(Node{ID: rd.id, Kind: KindResource, Label: rd.kind + "/" + rd.name, Detail: detail})
		for _, f := range rd.files {
			addFile(f)
			if k.addEdge(Edge{From: "file:" + f, To: rd.id, Rel: RelDefines}) {
				semEdges++
			}
		}
		for _, tid := range sortedActiveTargets(idx.outRefs[rid], activeRes) {
			if k.addEdge(Edge{From: rid, To: tid, Rel: RelYAMLRef}) {
				semEdges++
			}
		}
	}
	return semEdges
}

func sortedActiveTargets(targets, activeRes map[string]bool) []string {
	var out []string
	for tid := range targets {
		if activeRes[tid] {
			out = append(out, tid)
		}
	}
	slices.Sort(out)
	return out
}

func emitYAMLValueAndSedEdges(k *scriptLayerSink, sg *scriptGraph, changed, activeFiles map[string]bool, addFile func(string)) int {
	semEdges := 0
	for rel, sf := range sg.byRel {
		if len(sf.valuesRefs) > 0 {
			vp := chartValuesPath(rel, sg.byRel)
			if vp != "" && (changed[rel] || changed[vp] || activeFiles[rel]) {
				addFile(rel)
				addFile(vp)
				if k.addEdge(Edge{From: "file:" + rel, To: "file:" + vp, Rel: RelValues}) {
					semEdges++
				}
			}
		}
		if len(sf.placeholders) > 0 {
			semEdges += emitYAMLSedEdgesForFile(k, sg, rel, sf, changed, activeFiles, addFile)
		}
	}
	return semEdges
}

func emitYAMLSedEdgesForFile(k *scriptLayerSink, sg *scriptGraph, rel string, sf *scriptFile,
	changed, activeFiles map[string]bool, addFile func(string)) int {
	semEdges := 0
	for otherRel, osf := range sg.byRel {
		if otherRel == rel || len(osf.sedTargets) == 0 {
			continue
		}
		if !changed[rel] && !activeFiles[rel] && !changed[otherRel] {
			continue
		}
		if hasPlaceholderOverlap(sf.placeholders, osf.sedTargets) {
			addFile(rel)
			addFile(otherRel)
			if k.addEdge(Edge{From: "file:" + rel, To: "file:" + otherRel, Rel: RelSed}) {
				semEdges++
			}
		}
	}
	return semEdges
}

func hasPlaceholderOverlap(placeholders, sedTargets []string) bool {
	for _, ph := range placeholders {
		if slices.Contains(sedTargets, ph) {
			return true
		}
	}
	return false
}

func (idx *yamlSemanticIndex) emitDriftEdges(k *scriptLayerSink, activeRes map[string]bool) (semEdges, driftCount int) {
	for _, rid := range idx.resOrder {
		if !activeRes[rid] {
			continue
		}
		rd := idx.resByID[rid]
		if len(rd.files) < 2 {
			continue
		}
		base := rd.files[0]
		for _, other := range rd.files[1:] {
			if k.addEdge(Edge{From: "file:" + base, To: "file:" + other, Rel: RelDrift}) {
				semEdges++
				driftCount++
			}
		}
	}
	return semEdges, driftCount
}

// applyYAMLSemantics 把 YAML/Helm 语义层写入快照（#222）：
//   - 资源节点 resource:<Kind>/<name>（定义边 file→resource）；
//   - 资源引用边 resource→resource（Deployment→Service/ConfigMap/Secret/PVC 等）；
//   - 模板→values.yaml 键引用边（file→file；
//     占位符→部署脚本 sed 替换方边（file→file）；
//   - 同 (kind,name) 跨部署路径并行定义漂移边 file→file（RelDrift）。
func applyYAMLSemantics(k *scriptLayerSink, sg *scriptGraph) (semEdges, driftCount int) {
	changed := make(map[string]bool, len(k.s.Changed))
	for _, c := range k.s.Changed {
		changed[c] = true
	}
	// v2026-12-18：YAML 语义层只纳入「与本轮改动相关」的资源——旧实现无条件
	// 把全仓所有 YAML 资源（如前端仓里一份示例 manifest + build/nslock-secret）
	// 塞进快照，纯 TS MR 也平白多出无关资源节点与语义边注记。相关性口径：
	//   ①改动文件本身是 YAML/Helm 路径（该目录=一个部署单元，同目录资源全部纳入）；
	//   ②从①的资源沿引用边双向扩 2 跳（改 ConfigMap 波及引用它的 Deployment 等）；
	//   ③values/sed 边仅当任一端涉及本轮改动或活动 YAML 文件。
	changedYAMLDirs := collectChangedYAMLDirs(k.s.Changed, sg)
	addFile := func(rel string) {
		depth := 0
		if !changed[rel] {
			depth = 1
		}
		k.addNode(Node{
			ID: "file:" + rel, Kind: KindFile, Label: shortLabel(rel),
			Changed: changed[rel], Detail: rel, Depth: depth,
		})
	}

	idx := buildYAMLSemanticIndex(sg)
	activeRes := idx.activeResources(k, changed, changedYAMLDirs)
	activeFiles := idx.activeFiles(activeRes, changed, changedYAMLDirs, sg)

	semEdges += idx.emitResources(k, activeRes, addFile)
	semEdges += emitYAMLValueAndSedEdges(k, sg, changed, activeFiles, addFile)
	driftSem, driftCount := idx.emitDriftEdges(k, activeRes)
	return semEdges + driftSem, driftCount
}

// chartValuesPath 找模板文件所属 Helm chart 的 values.yaml（向上找 Chart.yaml）。
func chartValuesPath(rel string, byRel map[string]*scriptFile) string {
	d := filepath.ToSlash(filepath.Dir(rel))
	for {
		chart := filepath.ToSlash(filepath.Join(d, "Chart.yaml"))
		if _, ok := byRel[chart]; ok {
			vals := filepath.ToSlash(filepath.Join(d, "values.yaml"))
			if _, ok := byRel[vals]; ok {
				return vals
			}
			return ""
		}
		if d == "." || d == "" || d == "/" {
			return ""
		}
		d = filepath.ToSlash(filepath.Dir(d))
	}
}

func strconvItoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}
