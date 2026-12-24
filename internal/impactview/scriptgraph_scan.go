// scriptgraph_scan.go —— 词法面采集与单文件解析：遍历/索引/各语言 parse*。

package impactview

import (
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/oagentkit/textx/codeintel"
)

// scanScripts 遍历收集词法面文件（codeintel.ScanExts）并解析。预算到点即停。
func scanScripts(dir string, deadline time.Time) *scriptGraph {
	paths := scanScriptPaths(dir)
	if len(paths) == 0 {
		return nil
	}
	slices.Sort(paths)
	fileSet, suffixIdx, crateSrc := buildScanIndexes(paths)
	resolver := buildJSImportResolver(dir, fileSet, deadline)
	sg := &scriptGraph{byRel: map[string]*scriptFile{}}
	for _, rel := range paths {
		if time.Now().After(deadline) {
			break
		}
		b, ok := readScriptFile(filepath.Join(dir, rel))
		if !ok {
			continue
		}
		sg.byRel[rel] = parseScriptFileWithResolver(rel, string(b), fileSet, suffixIdx, crateSrc, resolver)
	}
	if len(sg.byRel) == 0 {
		return nil
	}
	return sg
}

// readScriptFile 有界读取词法面单文件（上限 maxScriptReadBytes）：先判常规
// 文件与大小，再用 LimitReader 兜底读入——不把超大文件/无 EOF 设备整读进
// 内存（#333：旧实现 os.ReadFile 先整读再判长度，指向 /dev/zero 会无限膨胀）。
func readScriptFile(path string) ([]byte, bool) {
	f, err := os.Open(path)
	if err != nil {
		return nil, false
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxScriptReadBytes {
		return nil, false
	}
	b, err := io.ReadAll(io.LimitReader(f, maxScriptReadBytes+1))
	if err != nil || len(b) > maxScriptReadBytes {
		return nil, false
	}
	return b, true
}

// scanScriptPaths 递归收集词法面文件相对路径（排除 .git/vendor/node_modules/
// .zcode，封顶 MaxScriptFiles；外层错误恒弃，walkFn 逐项容错——失败即降级面，
// 不阻断构建（P2-10 口径））。只收常规文件：符号链接文件会被 os.ReadFile
// 跟随读仓外宿主文件（#333，与 semsearch/codesearch 的 IsRegular 守卫同口径）。
func scanScriptPaths(dir string) []string {
	var paths []string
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
		if !d.Type().IsRegular() {
			return nil
		}
		if hasScanExt(filepath.Ext(path)) {
			if len(paths) >= MaxScriptFiles {
				return nil
			}
			if rel, rerr := filepath.Rel(dir, path); rerr == nil {
				paths = append(paths, rel)
			}
		}
		return nil
	})
	return paths
}

// vueExts 本地扩展面（2026-12-11 语言支持评估）：textx ScanExts 未含 .vue——
// Vue SFC 是前端仓（kylin-compute-console 等）的主体文件，缺边会让影响面退化
// 成文件级孤岛。上游化路径：textx langcap 收录 .vue 后删除本地项（lang_sync
// 测试同步口径）。
var vueExts = []string{".vue"}

// yamlExts 本地扩展面第二片（2026-12-11）：YAML/Helm 图层——deploy-kit 类
// 仓库的主体是 chart/kustomize YAML，缺层图面零边（2026-12-04 非 Go 仓实证
// 的低信息图面同病）。上游化路径同 vueExts。
// .tpl：Helm 命名模板 helper（templates/_helpers.tpl）形态——define/include
// 的主战场，漏了它名字边整批失效。
var yamlExts = []string{".yaml", ".yml", ".tpl"}

// hasScanExt 词法图层参与判定（codeintel.ScanExts ∪ 本地扩展面）。
func hasScanExt(ext string) bool {
	return codeintel.HasExt(codeintel.ScanExts, ext) ||
		codeintel.HasExt(vueExts, ext) ||
		codeintel.HasExt(yamlExts, ext)
}

// buildScanIndexes 解析用索引三件套：fileSet（仓内已知文件）、suffixIdx（段
// 边界后缀 → 完整 rel，JVM/Python 绝对模块共用）、crateSrc（Rust crate 根）。
func buildScanIndexes(paths []string) (map[string]bool, map[string]string, map[string]bool) {
	fileSet := make(map[string]bool, len(paths))
	for _, p := range paths {
		fileSet[p] = true
	}
	// 段边界后缀索引（v5.6.5）：包路径相对源根而非仓库根（Maven src/main/java、
	// Python src 布局同病）——键=任意段边界起的路径后缀，值=完整 rel（先到先得，
	// paths 已排序保证确定性）。JVM import 与 Python 绝对模块共用。
	suffixIdx := map[string]string{}
	for _, p := range paths {
		segs := strings.Split(p, "/")
		for i := range segs {
			key := strings.Join(segs[i:], "/")
			if _, ok := suffixIdx[key]; !ok {
				suffixIdx[key] = p
			}
		}
	}
	// Rust crate 根：**/src/{lib,main}.rs 所在的 src 目录（use crate:: 解析锚点；
	// workspace 多 crate 各自映射，取最长前缀归属）
	crateSrc := map[string]bool{}
	for _, p := range paths {
		d, b := filepath.Dir(p), filepath.Base(p)
		if (b == "lib.rs" || b == "main.rs") && strings.HasSuffix(d, "/src") {
			crateSrc[d] = true
		}
	}
	return fileSet, suffixIdx, crateSrc
}

// parseScriptFile 按扩展名分派单文件词法解析（未识别扩展返回空词法面文件，
// 与原样入图保持一致）。别名解析器为 nil 时仅相对 import 生效（兼容直接测试）。
func parseScriptFile(rel, text string, fileSet map[string]bool, suffixIdx map[string]string, crateSrc map[string]bool) *scriptFile {
	return parseScriptFileWithResolver(rel, text, fileSet, suffixIdx, crateSrc, nil)
}

func parseScriptFileWithResolver(rel, text string, fileSet map[string]bool, suffixIdx map[string]string, crateSrc map[string]bool, resolver *jsImportResolver) *scriptFile {
	sf := &scriptFile{rel: rel}
	switch ext := filepath.Ext(rel); {
	case ext == ".sh" || ext == ".bash":
		parseShellScript(sf, rel, text)
	case ext == ".py" || ext == ".pyw":
		parsePyScript(sf, rel, text, fileSet, suffixIdx)
	case ext == ".js" || ext == ".mjs" || ext == ".cjs" || ext == ".ts" || ext == ".jsx" || ext == ".tsx":
		parseJSScriptWith(sf, rel, text, fileSet, resolver)
	case ext == ".rs":
		parseRustScript(sf, rel, text, crateSrc, fileSet)
	case ext == ".java" || ext == ".kt":
		parseJVMScript(sf, text, suffixIdx)
	case ext == ".c" || ext == ".h" || ext == ".cpp" || ext == ".hpp" || ext == ".cc" || ext == ".cxx":
		parseCScript(sf, rel, text, fileSet)
	case ext == ".sql":
		parseSQLScript(sf, text)
	case ext == ".vue":
		parseVueScriptWith(sf, rel, text, fileSet, resolver)
	case ext == ".yaml" || ext == ".yml" || ext == ".tpl":
		parseYAMLScript(sf, rel, text, fileSet)
	}
	return sf
}

// parseShellScript shell：source 装载 + 函数定义 + 全量词元。
func parseShellScript(sf *scriptFile, rel, text string) {
	base := filepath.Dir(rel)
	for _, m := range reShellSrc.FindAllStringSubmatch(text, -1) {
		if p := resolveSourcePath(base, m[1]); p != "" {
			sf.srcs = appendUnique(sf.srcs, p)
		}
	}
	for _, m := range reFuncDef.FindAllStringSubmatch(text, MaxDefsPerFile) {
		name := m[1]
		if name == "" {
			name = m[2]
		}
		if name != "" {
			sf.defs = appendUnique(sf.defs, name)
		}
	}
	sf.tokens = map[string]bool{}
	for _, tk := range reToken.FindAllString(text, -1) {
		sf.tokens[tk] = true
	}
	// #222 部署脚本 sed 替换目标（s|<占位符>|<值>|g / s/<占位符>/<值>/g）
	for _, m := range reSedPair.FindAllStringSubmatch(text, -1) {
		if m[1] != "" {
			sf.sedTargets = appendUnique(sf.sedTargets, m[1])
		}
	}
}

// parsePyScript Python：import 面（v5.6.3，相对/绝对模块 → 仓内文件解析，
// 宁缺勿滥）+ def 进函数级 caller 检测 + 全量词元。
func parsePyScript(sf *scriptFile, rel, text string, fileSet map[string]bool, suffixIdx map[string]string) {
	for _, m := range rePyImport.FindAllStringSubmatch(text, -1) {
		mods := []string{m[1]}
		if m[2] != "" {
			mods = strings.Split(m[2], ",")
		}
		for _, mod := range mods {
			if p := resolvePyModule(filepath.Dir(rel), strings.TrimSpace(mod), fileSet, suffixIdx); p != "" {
				sf.srcs = appendUnique(sf.srcs, p)
			}
		}
	}
	for _, m := range rePyFunc.FindAllStringSubmatch(text, MaxDefsPerFile) {
		if m[1] != "" {
			sf.defs = appendUnique(sf.defs, m[1])
		}
	}
	sf.tokens = map[string]bool{}
	for _, tk := range reToken.FindAllString(text, -1) {
		sf.tokens[tk] = true
	}
}

// parseJSScriptWith JS/TS：文件级相对 import + tsconfig/workspace 别名（裸
// 第三方包名仍不入图）；函数级刻意不做（箭头函数/重导出形态太多，误报面失控）。
func parseJSScriptWith(sf *scriptFile, rel, text string, fileSet map[string]bool, resolver *jsImportResolver) {
	for _, m := range reJSImport.FindAllStringSubmatch(text, -1) {
		spec := ""
		for _, g := range m[1:] {
			if g != "" {
				spec = g
				break
			}
		}
		if p := resolveJSImport(rel, spec, fileSet, resolver); p != "" {
			sf.srcs = appendUnique(sf.srcs, p)
		}
	}
}

// parseVueScriptWith Vue SFC：剥离 <script>/<script setup> 块交给 JS 解析器
// （文件级相对/别名 import；模板/样式块不参与——模板内的组件引用在 <script> 的
// import 已覆盖，props/emit 等无文件级语义）。lang="ts" 同块处理。
func parseVueScriptWith(sf *scriptFile, rel, text string, fileSet map[string]bool, resolver *jsImportResolver) {
	for _, m := range reVueScript.FindAllStringSubmatch(text, -1) {
		if len(m) > 1 && strings.TrimSpace(m[1]) != "" {
			parseJSScriptWith(sf, rel, m[1], fileSet, resolver)
		}
	}
}

// parseYAMLScript YAML/Helm 词法面（2026-12-11 语言支持第二片）：
//   - Helm define "<name>" → defs；include/template "<name>" → 完整名入
//     tokens——caller 边机制（tokens∩defs）原样复用，无图面改动；
//   - kustomization resources/patches/bases 列表项与 patches[].path 的
//     显式 .yaml/.yml 引用 → srcs（source 反向闭包，改动被引用文件可见）。
func parseYAMLScript(sf *scriptFile, rel, text string, fileSet map[string]bool) {
	for _, m := range reHelmDefine.FindAllStringSubmatch(text, MaxDefsPerFile) {
		if m[1] != "" {
			sf.defs = appendUnique(sf.defs, m[1])
		}
	}
	var inc []string
	for _, m := range reHelmInclude.FindAllStringSubmatch(text, -1) {
		if m[1] != "" {
			inc = appendUnique(inc, m[1])
		}
	}
	if len(inc) > 0 {
		if sf.tokens == nil {
			sf.tokens = map[string]bool{}
		}
		for _, name := range inc {
			sf.tokens[name] = true
		}
	}
	for _, m := range reYAMLPathRef.FindAllStringSubmatch(text, -1) {
		if p := resolveYAMLRel(rel, m[1], fileSet); p != "" {
			sf.srcs = appendUnique(sf.srcs, p)
		}
	}
	// #222 YAML/Helm 语义面：apiVersion/kind/metadata.name → 资源节点；资源引用
	// 名（configMapRef/secretRef/claimName/serviceName 等）；模板 .Values 键引用；
	// 占位符（__X__ / ${X}）供部署脚本 sed 配对。
	if m := reYAMLKind.FindStringSubmatch(text); len(m) > 1 {
		sf.resKind = strings.TrimSpace(m[1])
	}
	if m := reYAMLMetaName.FindStringSubmatch(text); len(m) > 1 {
		sf.resName = strings.Trim(strings.TrimSpace(m[1]), `"'`)
	}
	for _, m := range reYAMLRef.FindAllStringSubmatch(text, -1) {
		if m[1] != "" {
			sf.refNames = appendUnique(sf.refNames, m[1])
		}
	}
	for _, m := range reYAMLValuesKey.FindAllStringSubmatch(text, -1) {
		if m[1] != "" {
			sf.valuesRefs = appendUnique(sf.valuesRefs, m[1])
		}
	}
	for _, m := range reYAMLPlaceholder.FindAllStringSubmatch(text, -1) {
		name := m[1]
		if name == "" {
			name = m[2]
		}
		if name != "" {
			sf.placeholders = appendUnique(sf.placeholders, name)
		}
	}
}

// parseRustScript Rust：mod 声明 + use 路径（crate:: 归属锚点）+ fn 定义 + 词元。
func parseRustScript(sf *scriptFile, rel, text string, crateSrc map[string]bool, fileSet map[string]bool) {
	for _, m := range reRustMod.FindAllStringSubmatch(text, -1) {
		if p := resolveRustMod(rel, m[1], fileSet); p != "" {
			sf.srcs = appendUnique(sf.srcs, p)
		}
	}
	for _, m := range reRustUse.FindAllStringSubmatch(text, -1) {
		if p := resolveRustUse(rel, m[1], crateSrc, fileSet); p != "" {
			sf.srcs = appendUnique(sf.srcs, p)
		}
	}
	for _, m := range reRustFunc.FindAllStringSubmatch(text, MaxDefsPerFile) {
		if m[1] != "" {
			sf.defs = appendUnique(sf.defs, m[1])
		}
	}
	sf.tokens = map[string]bool{}
	for _, tk := range reToken.FindAllString(text, -1) {
		sf.tokens[tk] = true
	}
}

// parseJVMScript JVM 系：只做文件级跨包 import（方法定义形态太多不做函数级；
// 同包同目录的隐式耦合不画——会密成毛线团）。
func parseJVMScript(sf *scriptFile, text string, suffixIdx map[string]string) {
	for _, m := range reJavaImport.FindAllStringSubmatch(text, -1) {
		if p := resolveJvmImport(m[1], suffixIdx); p != "" {
			sf.srcs = appendUnique(sf.srcs, p)
		}
	}
}

// parseCScript C/C++：双引号 #include（本仓相对头文件）解析。
func parseCScript(sf *scriptFile, rel, text string, fileSet map[string]bool) {
	for _, m := range reCInclude.FindAllStringSubmatch(text, -1) {
		if p := resolveCInclude(rel, m[1], fileSet); p != "" {
			sf.srcs = appendUnique(sf.srcs, p)
		}
	}
}

// parseSQLScript SQL：写表/读表抽取（读表剔除自身写表）。
func parseSQLScript(sf *scriptFile, text string) {
	for _, m := range reSQLWrite.FindAllStringSubmatch(text, -1) {
		sf.writesTbl = appendUnique(sf.writesTbl, strings.ToLower(m[1]))
	}
	for _, m := range reSQLRead.FindAllStringSubmatch(text, -1) {
		t := strings.ToLower(m[1])
		if !containsStr(sf.writesTbl, t) {
			sf.readsTbl = appendUnique(sf.readsTbl, t)
		}
	}
}
