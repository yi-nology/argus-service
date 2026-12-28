// funcdiff_script.go —— 词法面函数级 diff（v5.6.4 起步 shell/py，v5.6.5 rust，
// v6.6.0 补 js/ts）：复用 FuncDiff 契约与三出口渲染（mermaid 图 diff/HTML 双列
// 卡片/prompt 行），数据面走词法定义提取；参与扩展名单源 codeintel.FuncDiffExts。
//
// 与 Go 版（funcdiff.go AST 对齐）的刻意差异：
//   - Calls 出边集合留空——词法面语言的"调用关系"是词法级，函数体内的引用
//     需要全仓 def 索引才不误报，边际价值撑不起复杂度；调用位故事由
//     scriptgraph 的 caller 边承载，这里只做"函数增删/签名与体量变化"。
//   - 对齐键=函数名（词法面语言无 Go 式重载；TS 重载签名无函数体不入表）；
//     签名=定义行原文（截断）。
//   - touched 语义与 Go 同：函数定义行不在本轮 hunk 区间内的不报（防
//     大重排文件刷屏）。
//   - js/ts 取保守定义形态集（function/箭头赋值/类方法），多行参数表与
//     复杂装饰器形态刻意不做——图层 v5.6.3「误报面失控」判定的同款宁缺勿滥。

package impactview

import (
	"cmp"
	"context"
	"hash/fnv"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/oagentkit/textx/codeintel"
	"github.com/yi-nology/argus/internal/execx"
)

// scriptFuncDef 词法函数定义（起始行/签名头原文/体量近似行数）。
type scriptFuncDef struct {
	name     string
	line     int
	sig      string
	body     int
	bodyHash string // 函数体文本指纹（行数不变体变的感知，v5.6.4）
}

// scriptExts 脚本函数级 diff 的参与扩展名（codeintel.FuncDiffExts 单源）。
func scriptExts(f string) bool {
	return codeintel.HasExt(codeintel.FuncDiffExts, strings.ToLower(filepath.Ext(f)))
}

// hasScriptChanged 改动清单是否含词法面函数级 diff 参与文件。
func hasScriptChanged(changed []string) bool {
	for _, f := range changed {
		if scriptExts(f) {
			return true
		}
	}
	return false
}

func filterScriptDiffFiles(changed []string) []string {
	var files []string
	for _, f := range changed {
		if scriptExts(f) {
			files = append(files, f)
		}
	}
	slices.Sort(files)
	return files
}

func removedScriptDiffs(file string, defs []scriptFuncDef) []FuncDiff {
	out := make([]FuncDiff, 0, len(defs))
	for _, d := range defs {
		out = append(out, FuncDiff{
			File: file, Name: d.name, Status: FuncRemoved,
			Before: &FuncSnap{Signature: d.sig, Lines: d.body, BodyHash: d.bodyHash},
		})
	}
	return out
}

func diffOneScriptFunc(file string, prev scriptFuncDef, existed, isNewFile, touched bool, cur scriptFuncDef) (FuncDiff, bool) {
	if !existed {
		if !isNewFile && !touched {
			return FuncDiff{}, false // 未触达的新函数不收编（与 Go 版同防噪）
		}
		return FuncDiff{
			File: file, Name: cur.name, Status: FuncAdded,
			After: &FuncSnap{Signature: cur.sig, Lines: cur.body, BodyHash: cur.bodyHash},
		}, true
	}
	if !isNewFile && !touched {
		return FuncDiff{}, false
	}
	if prev.sig == cur.sig && prev.body == cur.body && prev.bodyHash == cur.bodyHash {
		return FuncDiff{}, false // 触达但定义面无变化（注释/空行级）
	}
	return FuncDiff{
		File: file, Name: cur.name, Status: FuncModified,
		SigSame: prev.sig == cur.sig,
		Before:  &FuncSnap{Signature: prev.sig, Lines: prev.body, BodyHash: prev.bodyHash},
		After:   &FuncSnap{Signature: cur.sig, Lines: cur.body, BodyHash: cur.bodyHash},
	}, true
}

func compareScriptFuncDiffs(file string, beforeDefs, afterDefs []scriptFuncDef,
	beforeOK, isNewFile bool, fileRanges [][2]int) []FuncDiff {
	beforeIdx := make(map[string]scriptFuncDef, len(beforeDefs))
	for _, d := range beforeDefs {
		beforeIdx[d.name] = d
	}
	var out []FuncDiff
	for _, d := range afterDefs {
		prev, existed := beforeIdx[d.name]
		if fd, ok := diffOneScriptFunc(file, prev, existed, isNewFile, lineTouched(d.line, fileRanges), d); ok {
			out = append(out, fd)
		}
	}
	if beforeOK {
		afterIdx := make(map[string]bool, len(afterDefs))
		for _, d := range afterDefs {
			afterIdx[d.name] = true
		}
		for _, d := range beforeDefs {
			if !afterIdx[d.name] {
				out = append(out, removedScriptDiffs(file, []scriptFuncDef{d})...)
			}
		}
	}
	return out
}

func diffSingleScriptFile(ctx context.Context, dir, baseRef, rel string, baseRefOK bool,
	ranges map[string][][2]int) ([]FuncDiff, string) {
	afterDefs, afterOK := diskScriptFuncs(dir, rel)
	beforeDefs, beforeOK := gitScriptFuncs(ctx, dir, baseRef, rel)
	if !afterOK {
		return removedScriptDiffs(rel, beforeDefs), diskScriptUnreadableNote(dir, rel)
	}
	var note string
	isNewFile := false
	if !beforeOK && baseRefOK {
		if gitPathInRef(ctx, dir, baseRef, rel) {
			note = rel + ":base 版本不可达（按新文件处理，函数全量新增口径）"
		} else {
			isNewFile = true
		}
	}
	return compareScriptFuncDiffs(rel, beforeDefs, afterDefs, beforeOK, isNewFile, ranges[rel]), note
}

// diffScriptFunctions 对 changed 的词法面文件做函数级词法对比。
// ranges 语义与 Go 版一致（hunk 行区间）。永不报错：逐文件降级记 Note。
func diffScriptFunctions(ctx context.Context, dir, baseRef string, changed []string,
	ranges map[string][][2]int) ([]FuncDiff, []string) {
	var notes []string
	files := filterScriptDiffFiles(changed)
	if len(files) == 0 {
		return nil, notes
	}
	if len(files) > MaxFuncDiffFiles {
		notes = append(notes, "改动脚本文件超函数级对比上限（"+strconv.Itoa(MaxFuncDiffFiles)+"），仅对比前序部分")
		files = files[:MaxFuncDiffFiles]
	}
	// base 参照本身是否可得：可得时「git show 取不到单文件」= 真实新增文件（正常
	// 情况），不再逐文件刷「base 版本不可达」噪声注记；仅参照整体不可达才记一次。
	baseRefOK := baseRef != "" && gitRefExists(ctx, dir, baseRef)
	if baseRef != "" && !baseRefOK {
		notes = append(notes, "base 参照不可达（"+baseRef+"），函数级对比按新增口径处理")
	}
	var out []FuncDiff
	for _, f := range files {
		fileDiffs, note := diffSingleScriptFile(ctx, dir, baseRef, f, baseRefOK, ranges)
		if note != "" {
			notes = append(notes, note)
		}
		out = append(out, fileDiffs...)
	}
	if len(out) > MaxFuncDiffs {
		out = out[:MaxFuncDiffs]
		notes = append(notes, "函数级 diff 超 "+strconv.Itoa(MaxFuncDiffs)+" 条已截断")
	}
	return out, notes
}

// gitRefExists base 参照是否可解析为 commit。
func gitRefExists(ctx context.Context, dir, ref string) bool {
	req := execx.ProcessRequest{
		Argv:    []string{"git", "-C", dir, "rev-parse", "--verify", "--quiet", ref + "^{commit}"},
		Timeout: gitShowTimeout,
	}
	out, _, code, err := execx.ProcessRun(ctx, req)
	return err == nil && code == 0 && len(strings.TrimSpace(string(out))) > 0
}

// gitPathInRef base 树中是否存在该路径（cat-file -e；存在返回 true）。
func gitPathInRef(ctx context.Context, dir, ref, rel string) bool {
	req := execx.ProcessRequest{
		Argv:    []string{"git", "-C", dir, "cat-file", "-e", ref + ":" + rel},
		Timeout: gitShowTimeout,
	}
	_, _, code, err := execx.ProcessRun(ctx, req)
	return err == nil && code == 0
}

// diskScriptFuncs 工作副本侧定义提取；文件不存在/非常规/超限 ok=false
// （取不到定义口径）。走与 #333 同款 readScriptFile 有界读取：先判常规
// 文件与大小上限，再用 LimitReader 兜底——不跟随符号链接读仓外宿主文件
// （/dev/zero、/etc/passwd 等），也不整读超大文件（#361；上限
// maxScriptReadBytes，不超过 base 侧 gitScriptFuncs 的 maxFuncFileBytes）。
func diskScriptFuncs(dir, rel string) ([]scriptFuncDef, bool) {
	b, ok := readDiskScript(dir, rel)
	if !ok {
		return nil, false
	}
	return scriptFuncDefs(string(b), extOf(rel)), true
}

// gitScriptFuncs base 侧定义提取；取不到（新文件/深历史缺失）ok=false。
func gitScriptFuncs(ctx context.Context, dir, ref, rel string) ([]scriptFuncDef, bool) {
	req := execx.ProcessRequest{
		Argv:    []string{"git", "-C", dir, "show", ref + ":" + rel},
		Timeout: gitShowTimeout,
	}
	out, _, code, err := execx.ProcessRun(ctx, req)
	if err != nil || code != 0 || len(out) == 0 || len(out) > maxFuncFileBytes {
		return nil, false
	}
	return scriptFuncDefs(string(out), extOf(rel)), true
}

// reJSFunc js/ts 词法函数定义（v6.6.0 保守形态集，三组=三种形态的函数名）：
// 1. function 声明（含 export/async/generator 前缀）；2. const/let/var 箭头或
// function 赋值（参数表单行）；3. 类方法（缩进≥1，含访问性/static/async/泛型/
// 返回类型标注；get/set 访问器，语句关键字名由 jsDefKeyword 滤除）。
// 多行参数表/复杂装饰器形态刻意不做（宁缺勿滥：错函数比漏函数毒）。
var reJSFunc = regexp.MustCompile(`(?m)^[ \t]*(?:export[ \t]+(?:default[ \t]+)?)?(?:async[ \t]+)?function[ \t]*\*?[ \t]*([A-Za-z_$][\w$]*)` +
	`|^[ \t]*(?:export[ \t]+)?(?:const|let|var)[ \t]+([A-Za-z_$][\w$]*)[ \t]*=[ \t]*(?:async[ \t]+)?(?:function\b|\([^)\n]*\)[ \t]*=>|[A-Za-z_$][\w$]*[ \t]*=>)` +
	`|^[ \t]+(?:public[ \t]+|private[ \t]+|protected[ \t]+|static[ \t]+|readonly[ \t]+|abstract[ \t]+|override[ \t]+|async[ \t]+|\*[ \t]*)*(?:get[ \t]+|set[ \t]+)?([A-Za-z_$][\w$]*)[ \t]*(?:<[^>\n]*>)?[ \t]*\([^)\n]*\)[ \t]*(?::[^={]*)?\{[ \t]*$`)

// jsDefKeyword 类方法形态（reJSFunc 分支 3）的语句关键字黑名单。
var jsDefKeyword = map[string]bool{
	"if": true, "for": true, "while": true, "switch": true, "catch": true,
	"return": true, "else": true, "do": true, "try": true, "function": true,
	"new": true, "typeof": true, "await": true, "case": true, "delete": true,
	"void": true, "throw": true, "break": true, "continue": true, "in": true,
	"of": true, "instanceof": true, "finally": true, "with": true,
}

type scriptFuncHit struct {
	name, sig string
	line, off int
}

func firstMatchedGroup(text string, loc []int, groups []int) string {
	for _, g := range groups {
		if loc[g] >= 0 {
			return text[loc[g]:loc[g+1]]
		}
	}
	return ""
}

func collectSingleGroupHits(text string, re *regexp.Regexp, reject map[string]bool) []scriptFuncHit {
	var hits []scriptFuncHit
	for _, loc := range re.FindAllStringSubmatchIndex(text, MaxDefsPerFile) {
		if loc[2] < 0 {
			continue
		}
		name := text[loc[2]:loc[3]]
		if reject[name] {
			continue
		}
		hits = append(hits, scriptFuncHit{
			name: name, sig: truncateRunes(defLineAt(text, loc[0]), 200),
			line: strings.Count(text[:loc[0]], "\n") + 1, off: loc[0],
		})
	}
	return hits
}

func collectMultiGroupHits(text string, re *regexp.Regexp, groups []int, reject map[string]bool) []scriptFuncHit {
	var hits []scriptFuncHit
	for _, loc := range re.FindAllStringSubmatchIndex(text, MaxDefsPerFile) {
		name := firstMatchedGroup(text, loc, groups)
		if name == "" || reject[name] {
			continue
		}
		hits = append(hits, scriptFuncHit{
			name: name, sig: truncateRunes(defLineAt(text, loc[0]), 200),
			line: strings.Count(text[:loc[0]], "\n") + 1, off: loc[0],
		})
	}
	return hits
}

func extractScriptHits(text, ext string) []scriptFuncHit {
	switch ext {
	case ".py", ".pyw":
		return collectSingleGroupHits(text, rePyFunc, nil)
	case ".js", ".ts":
		return collectMultiGroupHits(text, reJSFunc, []int{2, 4, 6}, jsDefKeyword)
	case ".rs":
		// rust fn（含 pub/async 形态）；trait impl 与普通 fn 同词法口径
		return collectSingleGroupHits(text, reRustFunc, nil)
	default:
		return collectMultiGroupHits(text, reFuncDef, []int{2, 4}, nil)
	}
}

// scriptFuncDefs 定义提取：shell（reFuncDef）/py（rePyFunc）/rust（reRustFunc）/
// js·ts（reJSFunc），按起始行序。
// body=到下一顶层定义的行数近似（函数体量变化感知够用）。
func scriptFuncDefs(text, ext string) []scriptFuncDef {
	hits := extractScriptHits(text, ext)
	slices.SortStableFunc(hits, func(a, b scriptFuncHit) int { return cmp.Compare(a.line, b.line) })
	total := strings.Count(text, "\n") + 1
	defs := make([]scriptFuncDef, len(hits))
	for i, h := range hits {
		endOff := len(text)
		body := total - h.line + 1
		if i+1 < len(hits) {
			body = hits[i+1].line - h.line
			endOff = hits[i+1].off
		}
		defs[i] = scriptFuncDef{name: h.name, line: h.line, sig: h.sig, body: body,
			bodyHash: bodyFingerprint(text[h.off:endOff])}
	}
	return defs
}

// bodyFingerprint 函数体文本指纹（FNV-1a 32 位 hex 截 8——只做"变没变"的
// 等价判定，不做内容还原；空白不归一：缩进变化算变化，与 diff 行口径一致）。
func bodyFingerprint(body string) string {
	h := fnv.New32a()
	h.Write([]byte(body))
	return strconv.FormatUint(uint64(h.Sum32()), 16)
}

// defLineAt 偏移所在行原文（行首到行尾，去空白尾）。
func defLineAt(text string, off int) string {
	start := strings.LastIndexByte(text[:off], '\n') + 1
	end := strings.IndexByte(text[off:], '\n')
	if end < 0 {
		end = len(text)
	} else {
		end += off
	}
	if end <= start {
		return ""
	}
	return strings.TrimRight(text[start:end], " \t\r")
}

// lineTouched 定义行是否落在本轮 hunk 行区间内（与 Go 侧 ranges 语义一致）。
func lineTouched(line int, rs [][2]int) bool {
	for _, r := range rs {
		if line >= r[0] && line <= r[1] {
			return true
		}
	}
	return false
}

// extOf 小写扩展名归族（.sh/.bash/.py/.pyw/.rs/.js/.ts；js 族与 ts 族共用
// reJSFunc，按族归一）。未知后缀落 .sh（调用面已由 scriptExts 闸过，仅防御）。
func extOf(rel string) string {
	rel = strings.ToLower(rel)
	switch {
	case strings.HasSuffix(rel, ".bash"):
		return ".bash"
	case strings.HasSuffix(rel, ".pyw"):
		return ".pyw"
	case strings.HasSuffix(rel, ".py"):
		return ".py"
	case strings.HasSuffix(rel, ".rs"):
		return ".rs"
	case strings.HasSuffix(rel, ".ts") || strings.HasSuffix(rel, ".tsx"):
		return ".ts"
	case strings.HasSuffix(rel, ".js") || strings.HasSuffix(rel, ".mjs") ||
		strings.HasSuffix(rel, ".cjs") || strings.HasSuffix(rel, ".jsx"):
		return ".js"
	default:
		return ".sh"
	}
}

// filepath rel 路径安全拼接（防 rel 以 / 开头越出 dir——changed 来源可信，
// 防御性保持与 scanScripts 同水位）。
func relJoin(rel string) string {
	return strings.TrimPrefix(strings.ReplaceAll(rel, "\\", "/"), "/")
}
