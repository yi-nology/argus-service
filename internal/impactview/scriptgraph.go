// scriptgraph.go —— 非 Go 仓的词法影响图（v5.6.0 多语言图谱引擎首批）。
//
// Go 侧有 go.mod import 闭包与 AST 符号面；shell/SQL 仓过去只剩文件层孤岛
// （deploy-sql 实弹：mermaid 里 4 个红盒之间零条边）。本层用与 codeintel 同
// 纪律的词法启发补三类真边：
//   - source：shell 的 `source x.sh` / `. x.sh` 装载关系（含沿装载链传递）；
//   - caller：shell 函数定义 → 他文件调用位（复用 L2 的 RelCaller 词表）；
//   - lineage：SQL 表写入（CREATE/INSERT/UPDATE/DELETE/ALTER）→ 读方（FROM/JOIN），
//     经 table 枢纽节点两跳表达（改动文件→表→消费方）。
//
// v5.6.3 起扩 py/js/ts import 边、v5.6.5 起扩 rust mod/use、jvm import、
// c-family include（函数级只做 shell/py/rust，js/jvm 刻意不做——误报面失控，
// 见各 case 注释）。参与扩展名单源 langcap.GraphScanExts（v6.6.0）。
//
// 刻意不引 AST/新依赖：误报由封顶+Notes 表达，价值在"让受影响面可见"而非完备。

package impactview

import (
	"context"
	"regexp"
	"slices"
	"strconv"
	"time"
)

// 关系词表扩展与节点种类（与 types.go 同一契约面，只加不改）。
const (
	RelSource   = "source"   // shell 装载：改动 → 装载它的文件（含传递）
	RelLineage  = "lineage"  // SQL 表血缘：改动文件→表（写）、表→消费方（读）
	RelContains = "contains" // v6.1.4 包含边：目录（包）→ 其内的 Go 文件（仅小仓文件级展开）
	KindTable   = "table"    // SQL 表枢纽节点
	// v5.7.4 函数级变更一等节点（仅 HTML 渲染层合成,快照与 mermaid 不含）：
	RelFuncOf    = "func_of"  // 归属边：改动文件 → 其函数级变更节点
	KindFuncDiff = "funcdiff" // 函数级变更节点（Detail 前缀=状态词表）
)

// 封顶：非 Go 仓常是巨型脚本仓，扫描与快照两头都要闸。
const (
	MaxScriptFiles     = 3000   // 词法扫描文件上限
	maxScriptReadBytes = 256000 // 单文件读取上限
	MaxScriptTargets   = 400    // 受影响面入快照上限
	MaxDefsPerFile     = 80     // 单 shell 文件入图函数上限
)

type scriptFile struct {
	rel       string
	srcs      []string        // 解析成功的装载目标（shell source / py·js import，相对路径）
	defs      []string        // 定义的函数名（shell fn()/py def；JS 不做函数级）
	tokens    map[string]bool // 词元集（调用检测用）
	writesTbl []string        // SQL 写表（CREATE/INSERT/UPDATE/DELETE/ALTER）
	readsTbl  []string        // SQL 读表（FROM/JOIN，不含自身写表）
	// #222 YAML/Helm 语义面（parseYAMLScript / parseShellScript 填充）
	resKind      string
	resName      string
	refNames     []string
	valuesRefs   []string
	placeholders []string
	sedTargets   []string
}

type scriptGraph struct {
	byRel     map[string]*scriptFile
	sourcedBy map[string][]string // target → 装载它的文件
	callersOf map[string][]string // func name → 调用它的文件（不含定义文件）
	readsBy   map[string][]string // table → 触碰（读/写）它的文件（不含写入方自身）
}

var (
	reShellSrc = regexp.MustCompile(`(?m)^[ \t]*(?:source|\.)[ \t]+([^\n#]+)`)
	reFuncDef  = regexp.MustCompile(`(?m)^[ \t]*(?:function[ \t]+)?([a-zA-Z_][a-zA-Z0-9_]*)[ \t]*\(\s*\)[ \t\r\n]*\{|^[ \t]*function[ \t]+([a-zA-Z_][a-zA-Z0-9_]*)[ \t\r\n]*\{`)
	rePyFunc   = regexp.MustCompile(`(?m)^[ \t]*def[ \t]+([a-zA-Z_][a-zA-Z0-9_]*)[ \t]*\(`)
	// import x.y[, z] / from x.y import …（from 的模块可为相对点前缀）
	rePyImport = regexp.MustCompile(`(?m)^[ \t]*(?:from[ \t]+(\.+[\w.]*|[\w.]+)[ \t]+import|import[ \t]+([\w.]+(?:[ \t]*,[ \t]*[\w.]+)*))`)
	// require("x") / import … from "x" / export … from "x" / import "x"（CJS+ESM：
	// from 在路径之后，与 Python 语法相反——首版写反实弹即漏）。
	// v2026-12-18：支持多行 import/export 花括号列表（真实前端仓常见形态：
	// `import {\n a,\n b,\n} from '...'`；旧正则 [^;\n]* 在换行处截断整条漏边）。
	// 字符类不含引号/分号，防跨越语句吞到字符串字面量里的 from。
	reJSImport = regexp.MustCompile(`(?:require\(\s*["']([^"']+)["']\s*\)|(?:^|[;\n])[ \t]*(?:import|export)\s+(?:type\s+)?[\w$*,{}\s]+?\bfrom\s*["']([^"']+)["']|(?:^|[;\n])[ \t]*import\s*["']([^"']+)["'])`)
	reToken    = regexp.MustCompile(`[a-zA-Z_][a-zA-Z0-9_]*`)
	// Vue：SFC <script>/<script setup> 块提取（v2026-12-11 语言支持；块内交
	// parseJSScript 做文件级 import 边）。
	reVueScript = regexp.MustCompile(`(?s)<script[^>]*>(.*?)</script>`)
	// YAML/Helm（v2026-12-11 语言支持第二片）：
	reHelmDefine  = regexp.MustCompile(`\{\{-?\s*define\s+"([^"]+)"`)
	reHelmInclude = regexp.MustCompile(`\{\{-?\s*(?:include|template)\s+"([^"]+)"`)
	// 路径引用：kustomization resources/patches/bases 列表项、patches[].path、
	// 以及任意 "- x.yaml" 清单项（启发式：显式 .yaml/.yml 才入图）。
	reYAMLPathRef = regexp.MustCompile(`(?m)^\s*(?:-\s+path:\s*|path:\s*|-\s+)["']?([A-Za-z0-9_./-]+\.ya?ml)["']?\s*$`)
	// #222 YAML/Helm 语义解析（词法级，不做完整 YAML parser）：
	reYAMLKind        = regexp.MustCompile(`(?m)^[ \t]*kind:[ \t]*["']?([A-Za-z][A-Za-z0-9]*)["']?[ \t]*$`)
	reYAMLMetaName    = regexp.MustCompile(`(?ms)^[ \t]*metadata:[ \t]*\n(?:[ \t]+.*\n){0,6}?[ \t]+name:[ \t]*([^\n#]+)`)
	reYAMLRef         = regexp.MustCompile(`(?m)(?:configMapRef|secretRef|configMap|secret|claimName|serviceName|service|persistentVolumeClaim|roleRef|serviceAccountName)[ \t]*:[ \t]*(?:\n[ \t]*)?(?:name:[ \t]*)?["']?([A-Za-z0-9][A-Za-z0-9._-]*)["']?`)
	reYAMLValuesKey   = regexp.MustCompile(`\{\{-?[^}]*?\.Values\.([A-Za-z0-9_.-]+)`)
	reYAMLPlaceholder = regexp.MustCompile(`(__[A-Z][A-Z0-9_]+__)|\$\{([A-Z][A-Z0-9_]+)\}`)
	reSedPair         = regexp.MustCompile(`s[|/#]([A-Za-z0-9_${}.-]+)[|/#][^|/#]*[|/#]g?`)
	// Rust：mod 声明（带分号=文件模块；inline `mod x {` 不产生文件不入图）/
	// use 路径（crate::/super::/self::，外部 crate 不入图）/ fn 定义
	reRustMod  = regexp.MustCompile(`(?m)^[ \t]*(?:pub(?:\([\w ]+\))?[ \t]+)?mod[ \t]+([a-zA-Z_]\w*)[ \t]*;`)
	reRustUse  = regexp.MustCompile(`(?m)^[ \t]*(?:pub(?:\([\w ]+\))?[ \t]+)?use[ \t]+([a-zA-Z_][\w]*::[\w:{}, ]*?)(?:[ \t]+as[ \t]+\w+)?[ \t]*;`)
	reRustFunc = regexp.MustCompile(`(?m)^[ \t]*(?:pub(?:\([\w ]+\))?[ \t]+)?(?:async[ \t]+)?fn[ \t]+([a-zA-Z_]\w*)`)
	// Java/Kotlin：import（通配 .* 不入图；静态导入同解析）
	reJavaImport = regexp.MustCompile(`(?m)^[ \t]*import[ \t]+(?:static[ \t]+)?([\w.]+)[ \t]*;`)
	// C/C++：#include "x.h"（双引号=本仓相对路径；<系统头> 不入图）
	reCInclude = regexp.MustCompile(`(?m)^[ \t]*#[ \t]*include[ \t]*"([^"]+)"`)
	// 引号/反引号/方括号起始的表名一律放过（字符类含 ` 不能进反引号原文，改双引号转义）
	reSQLWrite = regexp.MustCompile("(?i)\\b(?:CREATE\\s+TABLE(?:\\s+IF\\s+NOT\\s+EXISTS)?|CREATE\\s+(?:OR\\s+REPLACE\\s+)?VIEW|INSERT\\s+INTO|UPDATE|DELETE\\s+FROM|ALTER\\s+TABLE|MERGE\\s+INTO)\\s+[\"`\\[]?([a-zA-Z_][\\w$]*(?:\\.[a-zA-Z_][\\w$]*)?)")
	reSQLRead  = regexp.MustCompile("(?i)\\b(?:FROM|JOIN)\\s+[\"`\\[]?([a-zA-Z_][\\w$]*(?:\\.[a-zA-Z_][\\w$]*)?)")
)

// scriptLayerSink 词法层写入器：节点/边去重 + 唯一受影响文件/调用位/边数
// 计数 + 截断标记收拢。affected 自 v2026-12-18 起按唯一受影响文件集合计
// （旧口径按边计数，同一文件可被多个改动源重复计入，且传递闭包拍平后
// 「波及 N」严重虚高）。
type scriptLayerSink struct {
	s         *Snapshot
	nodeSeen  map[string]bool
	edgeSeen  map[Edge]bool
	changed   map[string]bool
	affected  map[string]bool
	callSites int
	edges     int
	hubCuts   int
	truncated bool
}

// newScriptLayerSink 以快照现有节点为去重基线构造写入器。
func newScriptLayerSink(s *Snapshot) *scriptLayerSink {
	k := &scriptLayerSink{
		s: s, nodeSeen: map[string]bool{}, edgeSeen: map[Edge]bool{},
		changed: map[string]bool{}, affected: map[string]bool{},
	}
	for _, n := range s.Nodes {
		k.nodeSeen[n.ID] = true
	}
	for _, c := range s.Changed {
		k.changed[c] = true
	}
	return k
}

// allowAffected 受影响文件预算闸：改动文件/已计入文件恒允许，新文件受
// MaxScriptTargets 唯一文件封顶约束（触顶置 truncated 返回 false）。
func (k *scriptLayerSink) allowAffected(rel string) bool {
	if k.changed[rel] || k.affected[rel] {
		return true
	}
	if len(k.affected) >= MaxScriptTargets {
		k.truncated = true
		return false
	}
	return true
}

// recordAffected 登记受影响文件（唯一计数；改动文件不计入）。
func (k *scriptLayerSink) recordAffected(rel string) {
	if !k.changed[rel] {
		k.affected[rel] = true
	}
}

// addNode 幂等加节点（已有同 ID 节点跳过）。
func (k *scriptLayerSink) addNode(n Node) {
	if !k.nodeSeen[n.ID] {
		k.nodeSeen[n.ID] = true
		k.s.Nodes = append(k.s.Nodes, n)
	}
}

// addEdge 幂等加边；返回是否首次写入（计数依据）。
func (k *scriptLayerSink) addEdge(e Edge) bool {
	if k.edgeSeen[e] {
		return false
	}
	k.edgeSeen[e] = true
	k.s.Edges = append(k.s.Edges, e)
	return true
}

// buildScriptLayer 扫描并回填快照的脚本/血缘层；返回（波及文件边数, 调用位数）。
// 非 Go 仓（go.mod 缺失）时由 Build 调用；预算内执行，永不报错，无边即零副作用。
func buildScriptLayer(ctx context.Context, dir string, s *Snapshot, deadline time.Time) (int, int) {
	sg := scanScripts(dir, deadline)
	if sg == nil || len(sg.byRel) == 0 {
		return 0, 0
	}
	indexReverse(sg)

	k := newScriptLayerSink(s)
	// source/import 反向闭包先做多源 BFS：全部改动文件的直接装载方（depth 1）
	// 先于任何 depth≥2 的传递方纳入，避免字典序靠前的改动源吃光预算。
	applySourceClosure(k, sg, s.Changed, deadline)
	for _, c := range s.Changed {
		if ctx.Err() != nil || time.Now().After(deadline) {
			k.truncated = true
			break
		}
		sf, ok := sg.byRel[c]
		if !ok {
			continue
		}
		applyScriptCallers(k, sg, c, sf)
		applySQLLineage(k, sg, c, sf)
	}

	semEdges, drift := applyYAMLSemantics(k, sg)
	if k.edges == 0 && semEdges == 0 {
		return 0, 0
	}
	if k.edges > 0 {
		note := "词法图补充：source/import 装载、函数调用、SQL 血缘边 " + strconv.Itoa(k.edges) + " 条"
		if k.hubCuts > 0 {
			note += "（枢纽文件停止深层扩散 " + strconv.Itoa(k.hubCuts) + " 处）"
		}
		if k.truncated {
			s.Stats.Truncated = true
			note += "（超封顶已截断）"
		}
		s.Notes = append(s.Notes, note)
	}
	if semEdges > 0 {
		note := "YAML/Helm 语义图补充：资源定义/引用/values/sed 边 " + strconv.Itoa(semEdges) + " 条"
		if drift > 0 {
			note += "（并行定义漂移 " + strconv.Itoa(drift) + " 处）"
		}
		s.Notes = append(s.Notes, note)
	}
	return len(k.affected), k.callSites
}

// genericScriptFnNames 脚本/多语言高频通用短函数名（P1-4，43 MR!23 实测）：
// err/info/usage 等几乎每个独立脚本都会各自定义一份，全仓纯词元碰撞会造出上百条
// 跨目录伪调用方边（sym:agent/ctl.sh:err -> file:db-init/lib/db.sh）。
// 命中此表时要求调用方与定义方存在显式 source/import 关系或位于同目录才建边。
var genericScriptFnNames = map[string]bool{
	"err": true, "warn": true, "info": true, "die": true, "log": true,
	"usage": true, "help": true, "main": true, "init": true, "run": true,
	"cleanup": true, "setup": true, "check": true, "ok": true, "fail": true,
	"debug": true, "msg": true, "status": true, "version": true,
}

// applyScriptCallers shell 函数 → 调用方（sym 枢纽，与 L2 同形态）。
func applyScriptCallers(k *scriptLayerSink, sg *scriptGraph, c string, sf *scriptFile) {
	// 预计算直接装载/导入 c 的文件集合，供通用短名去噪核验
	directImporters := map[string]bool{}
	for _, up := range sg.sourcedBy[c] {
		directImporters[up] = true
	}
	cDir := relDir(c)

	for _, fn := range sf.defs {
		callers := sg.callersOf[fn]
		if len(callers) == 0 {
			continue
		}
		isGeneric := genericScriptFnNames[fn]
		filtered := make([]string, 0, len(callers))
		for _, g := range callers {
			// 调用方自己也定义了同名函数且未装载 c：它调用的是自己的局部函数，非 c 的符号
			if gsf := sg.byRel[g]; gsf != nil && containsStr(gsf.defs, fn) && !directImporters[g] {
				continue
			}
			// 高频通用短名（err/info/usage 等）：无显式 source/import 且跨目录一律过滤
			if isGeneric && !directImporters[g] && relDir(g) != cDir {
				continue
			}
			filtered = append(filtered, g)
		}
		if len(filtered) == 0 {
			continue
		}
		symID := "sym:" + c + ":" + fn
		k.addNode(Node{ID: symID, Kind: KindSymbol, Label: fn + "()", Changed: true, Detail: c})
		for i, g := range filtered {
			if i >= MaxCallersPerSym {
				k.truncated = true
				break
			}
			if !k.allowAffected(g) {
				break
			}
			k.addNode(Node{ID: "file:" + g, Kind: KindFile, Label: shortLabel(g), Detail: g})
			k.recordAffected(g)
			if k.addEdge(Edge{From: symID, To: "file:" + g, Rel: RelCaller}) {
				k.callSites++
				k.edges++
			}
		}
	}
}

// applySQLLineage SQL 表血缘：写表 → table 枢纽 → 触碰方。
func applySQLLineage(k *scriptLayerSink, sg *scriptGraph, c string, sf *scriptFile) {
	cFile := "file:" + c
	for _, t := range sf.writesTbl {
		tid := "table:" + t
		k.addNode(Node{ID: tid, Kind: KindTable, Label: t, Detail: "table"})
		if k.addEdge(Edge{From: cFile, To: tid, Rel: RelLineage}) {
			k.edges++
		}
		for i, g := range sg.readsBy[t] {
			if i >= MaxCallersPerSym {
				k.truncated = true
				break
			}
			if !k.allowAffected(g) {
				break
			}
			k.addNode(Node{ID: "file:" + g, Kind: KindFile, Label: shortLabel(g), Detail: g})
			k.recordAffected(g)
			if k.addEdge(Edge{From: tid, To: "file:" + g, Rel: RelLineage}) {
				k.edges++
			}
		}
	}
}

// indexReverse 单遍建反向索引（避免 defs×files 的平方扫描）。
func indexReverse(sg *scriptGraph) {
	sg.sourcedBy = map[string][]string{}
	usersOf := map[string][]string{} // token(仅已知函数名) → 使用文件
	sg.readsBy = map[string][]string{}
	defNames := map[string]bool{}
	tblNames := map[string]bool{}
	for _, sf := range sg.byRel {
		for _, fn := range sf.defs {
			defNames[fn] = true
		}
		for _, t := range sf.writesTbl {
			tblNames[t] = true
		}
		for _, t := range sf.readsTbl {
			tblNames[t] = true
		}
	}
	for f, sf := range sg.byRel {
		for _, t := range sf.srcs {
			if _, ok := sg.byRel[t]; ok && t != f {
				sg.sourcedBy[t] = append(sg.sourcedBy[t], f)
			}
		}
		for tk := range sf.tokens {
			if defNames[tk] {
				usersOf[tk] = append(usersOf[tk], f)
			}
		}
		for _, t := range sf.writesTbl {
			sg.readsBy[t] = append(sg.readsBy[t], f)
		}
		for _, t := range sf.readsTbl {
			sg.readsBy[t] = append(sg.readsBy[t], f)
		}
	}
	sg.callersOf = map[string][]string{}
	for f, sf := range sg.byRel {
		for _, fn := range sf.defs {
			if len(fn) < 3 || fn == "main" {
				continue // 太短的名字误报面失控；main 人人都有
			}
			for _, u := range usersOf[fn] {
				if u == f {
					continue
				}
				sg.callersOf[fn] = append(sg.callersOf[fn], u)
			}
		}
	}
	// readsBy 剔除定义文件自身（写方读自己的表不是"消费方"）
	for t, fs := range sg.readsBy {
		keep := fs[:0]
		writers := map[string]bool{}
		for _, f := range fs {
			if containsStr(sg.byRel[f].writesTbl, t) {
				writers[f] = true
			}
		}
		for _, f := range fs {
			if !writers[f] {
				keep = append(keep, f)
			}
		}
		sg.readsBy[t] = keep
	}
	// 确定性（多源 BFS 封顶截断依赖稳定顺序，map 迭代随机会让截断漂移）
	for _, list := range sg.sourcedBy {
		slices.Sort(list)
	}
	for _, list := range sg.callersOf {
		slices.Sort(list)
	}
	for _, list := range sg.readsBy {
		slices.Sort(list)
	}
}
