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

// applyYAMLSemantics 把 YAML/Helm 语义层写入快照（#222）：
//   - 资源节点 resource:<Kind>/<name>（定义边 file→resource）；
//   - 资源引用边 resource→resource（Deployment→Service/ConfigMap/Secret/PVC 等）；
//   - 模板→values.yaml 键引用边（file→file；
//     占位符→部署脚本 sed 替换方边（file→file）；
//   - 同 (kind,name) 跨部署路径并行定义漂移边 file→file（RelDrift）。
func applyYAMLSemantics(k *scriptLayerSink, sg *scriptGraph) (semEdges, driftCount int) {
	changed := map[string]bool{}
	for _, c := range k.s.Changed {
		changed[c] = true
	}
	// v2026-12-18：YAML 语义层只纳入「与本轮改动相关」的资源——旧实现无条件
	// 把全仓所有 YAML 资源（如前端仓里一份示例 manifest + build/nslock-secret）
	// 塞进快照，纯 TS MR 也平白多出无关资源节点与语义边注记。相关性口径：
	//   ①改动文件本身是 YAML/Helm 路径（该目录=一个部署单元，同目录资源全部纳入）；
	//   ②从①的资源沿引用边双向扩 2 跳（改 ConfigMap 波及引用它的 Deployment 等）；
	//   ③values/sed 边仅当任一端涉及本轮改动或活动 YAML 文件。
	changedYAMLDirs := map[string]bool{}
	for _, c := range k.s.Changed {
		if _, ok := sg.byRel[c]; !ok {
			continue
		}
		switch strings.ToLower(filepath.Ext(c)) {
		case ".yaml", ".yml", ".tpl":
			changedYAMLDirs[filepath.ToSlash(filepath.Dir(c))] = true
		}
	}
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
	// 第一遍：资源索引（kind/name）；name→资源 ID 供引用解析
	type resDef struct {
		id    string
		kind  string
		name  string
		files []string
	}
	resByID := map[string]*resDef{}
	nameToRes := map[string][]string{}
	var resOrder []string
	resIDOf := func(sf *scriptFile) string {
		if sf.resKind == "" || sf.resName == "" {
			return ""
		}
		return "resource:" + sf.resKind + "/" + sf.resName
	}
	for rel, sf := range sg.byRel {
		rid := resIDOf(sf)
		if rid == "" {
			continue
		}
		rd := resByID[rid]
		if rd == nil {
			rd = &resDef{id: rid, kind: sf.resKind, name: sf.resName}
			resByID[rid] = rd
			nameToRes[sf.resName] = append(nameToRes[sf.resName], rid)
			resOrder = append(resOrder, rid)
		}
		rd.files = appendUnique(rd.files, rel)
	}
	sort.Strings(resOrder)
	// 资源引用图（双向）供相关集扩张
	outRefs := map[string]map[string]bool{}
	inRefs := map[string]map[string]bool{}
	for _, sf := range sg.byRel {
		rid := resIDOf(sf)
		if rid == "" || resByID[rid] == nil {
			continue
		}
		for _, name := range sf.refNames {
			for _, tid := range nameToRes[name] {
				if tid == rid || resByID[tid] == nil {
					continue
				}
				if outRefs[rid] == nil {
					outRefs[rid] = map[string]bool{}
				}
				if inRefs[tid] == nil {
					inRefs[tid] = map[string]bool{}
				}
				outRefs[rid][tid] = true
				inRefs[tid][rid] = true
			}
		}
	}
	// 相关资源集：改动 YAML 目录内资源 + 引用双向 2 跳
	const maxActiveYAMLResources = 80
	activeRes := map[string]bool{}
	var queue []string
	for _, rid := range resOrder {
		rd := resByID[rid]
		for _, f := range rd.files {
			if changed[f] || changedYAMLDirs[filepath.ToSlash(filepath.Dir(f))] {
				activeRes[rid] = true
				queue = append(queue, rid)
				break
			}
		}
	}
	for depth := 0; depth < 2 && len(queue) > 0; depth++ {
		var next []string
		for _, rid := range queue {
			var nbs []string
			for tid := range outRefs[rid] {
				nbs = append(nbs, tid)
			}
			for tid := range inRefs[rid] {
				nbs = append(nbs, tid)
			}
			slices.Sort(nbs)
			for _, tid := range nbs {
				if activeRes[tid] || resByID[tid] == nil {
					continue
				}
				if len(activeRes) >= maxActiveYAMLResources {
					k.truncated = true
					break
				}
				activeRes[tid] = true
				next = append(next, tid)
			}
		}
		queue = next
	}
	activeFiles := map[string]bool{}
	for _, rid := range resOrder {
		if activeRes[rid] {
			for _, f := range resByID[rid].files {
				activeFiles[f] = true
			}
		}
	}
	for c := range changed {
		if _, ok := sg.byRel[c]; ok && changedYAMLDirs[filepath.ToSlash(filepath.Dir(c))] {
			activeFiles[c] = true
		}
	}
	for _, rid := range resOrder {
		if !activeRes[rid] {
			continue
		}
		rd := resByID[rid]
		sort.Strings(rd.files)
		label := rd.kind + "/" + rd.name
		detail := strings.Join(rd.files, ", ")
		if len(rd.files) > 1 {
			detail = "并行定义 " + strconvItoa(len(rd.files)) + " 处: " + detail
		}
		k.addNode(Node{ID: rd.id, Kind: KindResource, Label: label, Detail: detail})
		for _, f := range rd.files {
			addFile(f)
			if k.addEdge(Edge{From: "file:" + f, To: rd.id, Rel: RelDefines}) {
				semEdges++
			}
		}
		// 资源引用边：仅两端均在相关集内
		var tids []string
		for tid := range outRefs[rid] {
			if activeRes[tid] {
				tids = append(tids, tid)
			}
		}
		slices.Sort(tids)
		for _, tid := range tids {
			if k.addEdge(Edge{From: rid, To: tid, Rel: RelYAMLRef}) {
				semEdges++
			}
		}
	}
	// 第二遍：values 键 / sed 占位符（仅本轮改动或活动 YAML 文件参与）
	for rel, sf := range sg.byRel {
		if len(sf.valuesRefs) > 0 {
			if vp := chartValuesPath(rel, sg.byRel); vp != "" &&
				(changed[rel] || changed[vp] || activeFiles[rel]) {
				addFile(rel)
				addFile(vp)
				if k.addEdge(Edge{From: "file:" + rel, To: "file:" + vp, Rel: RelValues}) {
					semEdges++
				}
			}
		}
		if len(sf.placeholders) > 0 {
			for otherRel, osf := range sg.byRel {
				if otherRel == rel || len(osf.sedTargets) == 0 {
					continue
				}
				if !changed[rel] && !activeFiles[rel] && !changed[otherRel] {
					continue
				}
				for _, ph := range sf.placeholders {
					if slices.Contains(osf.sedTargets, ph) {
						addFile(rel)
						addFile(otherRel)
						if k.addEdge(Edge{From: "file:" + rel, To: "file:" + otherRel, Rel: RelSed}) {
							semEdges++
						}
						break
					}
				}
			}
		}
	}
	// 并行定义漂移：仅相关资源
	for _, rid := range resOrder {
		if !activeRes[rid] {
			continue
		}
		rd := resByID[rid]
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
