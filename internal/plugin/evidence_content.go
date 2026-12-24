package plugin

// 证据内容对账与四态判定核心（v7.5 #68/#69）：从 evidence.go 拆出，
// 保持单文件在架构阈值（400 行）以内。

import (
	"errors"
	"io/fs"
	"strconv"
	"strings"

	"github.com/oekit/pkg/encoding"

	"github.com/yi-nology/argus/internal/domain"
)

// evidenceContent 证据内容对账期望（v7.5 #68，Finding 级可选输入）：
// Snippet=模型照抄的引用行片段；SHA256=引用行归一内容的摘要（自动化上游用）。
// 两者都空 = 未提供内容期望 → verified 不可达（上限 structurally_valid）。
type evidenceContent struct {
	Snippet string
	SHA256  string
}

// empty 是否未提供任何内容期望。
func (c evidenceContent) empty() bool { return c.Snippet == "" && c.SHA256 == "" }

// assessEvidenceStatus Finding 级四态核验核心（Phase 2 + v7.5 #68 内容对账）：
// 解析引用 → 逐 ref 判定 → 聚合取最差（domain.EvidenceStatusRank）。与 Claim
// 级 verifyEvidenceText 并存互不改（Claim 语义零动）：
//   - 无引用（纯文字/空）→ unverified「未提供结构化证据」（不再叫 verified）
//   - reader==nil → 集合级：在改动/触达集=structural，否则 unverified
//   - reader 读文件：fs.ErrNotExist→invalid；行号超界/空行/纯注释→unverified；
//     预算超限（ErrSourceFileTooLarge/任务预算）→unverified + 显式标注；
//     基础设施错误（非 NotExist）→集合级降级（不冤枉）；
//     结构全对 + HeadSHA 非空 + 内容对账通过→verified，否则 structural。
//
// 内容对账（#68 语义升级）：exp 非空时，至少一个可读引用行的归一内容必须
// 与 Snippet（空白归一后包含）或 SHA256（归一行内容的摘要）一致；全部对不上
// → unverified「内容与引用行不符」。exp 为空时无法对账 → verified 不可达，
// 降为 structurally_valid（引用可定位 ≠ 证据内容属实，不再冒充语义成立）。
//
// 预算（#69）：budget 非 nil 时限制本次批量核验的 ref 总数与总读取字节；
// 超限的 ref 记 unverified +「预算耗尽/截断」原因（不误判 invalid、不静默）。
//
// Ruling（spec §3 行号越界双写消歧）：行号越界归 unverified 非 invalid——
// 文件真实存在、引用指向不存在的行=待人工核实；invalid 留给根本不可评估
// （文件不存在/解析失败）。
func reconcileRefAssessment(ref EvidenceRef, a refAssessment, exp evidenceContent, budget *evidenceBudget) (refAssessment, bool, string) {
	if !a.Read && a.Lines == nil {
		return a, false, ""
	}
	if !budget.addFile(ref.File, a.Lines) {
		// 总字节预算在这一文件越界：本次引用按预算截断（不静默放行）。
		a.Status = domain.EvidenceUnverified
		a.Reason = "任务证据读取预算耗尽（总字节上限），已截断核验"
		a.Read = false
		return a, false, ""
	}
	if !a.Read || exp.empty() {
		return a, false, ""
	}
	ok, why := evidenceContentMatches(a.Line, exp)
	if !ok && ref.EndLine > ref.Line && len(a.Lines) > 0 {
		end := ref.EndLine
		if end > len(a.Lines) {
			end = len(a.Lines)
		}
		for ln := ref.Line; ln <= end; ln++ {
			if ok, _ = evidenceContentMatches(a.Lines[ln-1], exp); ok {
				break
			}
		}
	}
	if !ok && ref.EndLine <= ref.Line &&
		relocateEvidenceLine(ref.File, a.Lines, ref.Line, exp, evidenceRelocateWindow) > 0 {
		// P2-1（43 MR!23 实测）：模型偶发引用行号偏移数行但片段真实准确——
		// 仅在 ±30 行窗口内存在唯一非空非注释精确匹配时判内容对账通过，多行歧义不放行。
		ok = true
	}
	if ok {
		return a, true, ""
	}
	// #324：单 ref 内容对账失败必须落到该 ref 的 assessment 状态（unverified +
	// 原因），由聚合循环按最差状态计入 badRefs/reasons——此前只返回 false/why，
	// 多引用场景下只要有一个 ref 匹配即全局 matched=true，伪造引用既不降级也
	// 不告警（仍判 E3 verified）。
	if why == "" {
		why = "证据内容与引用行不符"
	}
	a.Status = domain.EvidenceUnverified
	a.Reason = why
	return a, false, why
}

func applyFinalContentVerdict(worst domain.EvidenceStatus, refs []EvidenceRef, exp evidenceContent,
	readable, matched bool, mismatchReason string, seen map[string]bool, badRefs []EvidenceRef, reasons []string,
) (domain.EvidenceStatus, []EvidenceRef, []string) {
	switch {
	case exp.empty() && worst == domain.EvidenceVerified:
		// 没有内容期望就没有对账依据：结构/版本都对也只能到 structural。
		worst = domain.EvidenceStructuralValid
	case !exp.empty() && readable && !matched:
		worst = worseStatus(worst, domain.EvidenceUnverified)
		for _, ref := range refs {
			badRefs = appendRefOnce(badRefs, seen, ref)
		}
		reasons = append(reasons, mismatchReason)
	}
	return worst, badRefs, reasons
}

func assessEvidenceStatus(s string, changed, touched []string, r SourceReader, exp evidenceContent, budget *evidenceBudget) (domain.EvidenceStatus, []EvidenceRef, string) {
	refs := ParseEvidenceRefs(s)
	if len(refs) == 0 {
		// 纯文字/空 = 无引用可校验：状态仍回写 unverified（供高危降级与统计消费），
		// 但不再产「⚠️ 证据待验证（未提供结构化证据…）」占位标注——渲染面此前每条
		// 无引用意见都挂一行噪声（2026-12-03 报告瘦身：信息在 Status，⚠️ 标注只留
		// 给"有引用但核验不过"的真问题）。
		return domain.EvidenceUnverified, nil, ""
	}
	inSet := fileSet(changed, touched)
	// 裸文件名补全（2026-12-14 kylin-insights-server!370 实证）：模型对深嵌套
	// 目录习惯只写文件名（builtin prompt 示例 "a.go:12" 即裸名形态），裸名在
	// 工作副本根目录必 ENOENT → 整条证据 invalid（E0「文件不存在于工作副本」），
	// 高危意见连带降级 medium——该 MR 7 轮 6/6 全 E0，而 ops 仓模型写了完整
	// 路径零 E0。改动集/触达集内 basename 唯一命中 → 补全为完整相对路径；
	// 同名多文件（歧义）不猜，保持原样走既有判定。
	// 裸文件名补全：先同 finding 内兄弟完整路径（消歧），再变更/触达集唯一 basename。
	resolveBareEvidenceRefs(refs, changed, touched)
	worst := domain.EvidenceVerified
	var badRefs []EvidenceRef
	var reasons []string
	seen := map[string]bool{}
	readable, matched := false, false
	mismatchReason := ""
	for _, ref := range refs {
		if !budget.allowRef() {
			worst = worseStatus(worst, domain.EvidenceUnverified)
			badRefs = appendRefOnce(badRefs, seen, ref)
			reasons = append(reasons, "任务证据读取预算耗尽（引用数上限），已截断核验")
			continue
		}
		a, refMatched, why := reconcileRefAssessment(ref, assessRef(ref, inSet, r), exp, budget)
		if refMatched {
			matched = true
		} else if why != "" && mismatchReason == "" {
			mismatchReason = why
		}
		if a.Read {
			readable = true
		}
		worst = worseStatus(worst, a.Status)
		if a.Status == domain.EvidenceInvalid || a.Status == domain.EvidenceUnverified {
			badRefs = appendRefOnce(badRefs, seen, ref)
			if a.Reason != "" {
				reasons = append(reasons, a.Reason)
			}
		}
	}
	worst, badRefs, reasons = applyFinalContentVerdict(
		worst, refs, exp, readable, matched, mismatchReason, seen, badRefs, reasons,
	)
	if worst == domain.EvidenceStructuralValid || worst == domain.EvidenceVerified {
		return worst, refs, ""
	}
	return worst, refs, formatEvidenceWarnNote(badRefs, reasons)
}

// indexEvidenceBases 建 basename → 完整相对路径索引（改动集+触达集；同名
// 多文件进 ambiguous 集合，调用方不猜）。
func indexEvidenceBases(changed, touched []string) (map[string]string, map[string]bool) {
	byBase := map[string]string{}
	ambiguous := map[string]bool{}
	add := func(f string) {
		b := f
		if i := strings.LastIndexByte(b, '/'); i >= 0 {
			b = b[i+1:]
		}
		if b == "" || b == "." {
			return
		}
		if prev, ok := byBase[b]; ok {
			if prev != f {
				ambiguous[b] = true
			}
			return
		}
		byBase[b] = f
	}
	for _, f := range changed {
		add(f)
	}
	for _, f := range touched {
		add(f)
	}
	return byBase, ambiguous
}

// refAssessment 单 ref 核验结果：状态 + 未通过原因 + 读取到的引用行原文。
// Read=true 表示读取成功且行号在界内，可参与内容对账；Lines 是读取到的
// 完整行表（仅引用，不复制——供任务级字节预算计量，同文件只计一次）。
type refAssessment struct {
	Status domain.EvidenceStatus
	Reason string
	Line   string
	Read   bool
	Lines  []string
}

// assessRef 单 ref 四态判定（见 assessEvidenceStatus 注释的分支语义）。
func assessRef(ref EvidenceRef, inSet map[string]bool, r SourceReader) refAssessment {
	if r == nil {
		if ref.Line > 0 && inSet[ref.File] {
			return refAssessment{Status: domain.EvidenceStructuralValid}
		}
		return refAssessment{Status: domain.EvidenceUnverified, Reason: "不在改动集/触达集，或行号无效"}
	}
	lines, err := r.ReadLines(ref.File)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return refAssessment{Status: domain.EvidenceInvalid, Reason: "文件不存在于工作副本"}
		}
		// #69 预算截断：文件存在但超出读取范围——降级并显式标注，不判 invalid。
		if errors.Is(err, ErrSourceFileTooLarge) {
			return refAssessment{Status: domain.EvidenceUnverified, Reason: "单文件超出读取预算（大小/行数），已截断核验"}
		}
		if errors.Is(err, ErrSourceBudgetExceeded) {
			return refAssessment{Status: domain.EvidenceUnverified, Reason: "任务读取预算耗尽（总字节），已截断核验"}
		}
		// 基础设施性失败（凭证/网络/围栏/超时）：集合级降级，不判 invalid 冤枉证据
		if inSet[ref.File] {
			return refAssessment{Status: domain.EvidenceStructuralValid}
		}
		return refAssessment{Status: domain.EvidenceUnverified, Reason: "读取失败（集合外文件）"}
	}
	if ref.Line > len(lines) {
		return refAssessment{Status: domain.EvidenceUnverified, Reason: "行号超出文件范围", Lines: lines}
	}
	end := ref.Line
	if ref.EndLine > ref.Line {
		end = ref.EndLine
		if end > len(lines) {
			end = len(lines) // 范围终点越界按文件尾收敛；仅起点越界才判超范围
		}
	}
	line := lines[ref.Line-1]
	if end == ref.Line {
		if !isCodeEvidenceLine(ref.File, line) {
			return refAssessment{Status: domain.EvidenceUnverified, Reason: "引用行为空行或纯注释行", Lines: lines}
		}
	} else {
		// 行范围：范围内至少存在一行代码即可定位（起始行可能是声明/注释，
		// 片段落在范围内后段仍应通过内容对账）。
		found := ""
		for ln := ref.Line; ln <= end; ln++ {
			if isCodeEvidenceLine(ref.File, lines[ln-1]) {
				found = lines[ln-1]
				break
			}
		}
		if found == "" {
			return refAssessment{Status: domain.EvidenceUnverified, Reason: "引用行为空行或纯注释行", Lines: lines}
		}
		line = found
	}
	if r.HeadSHA() == "" {
		return refAssessment{Status: domain.EvidenceStructuralValid, Line: line, Read: true, Lines: lines}
	}
	// 结构/版本全对；内容对账由聚合层裁决（exp 为空时上限 structural）。
	return refAssessment{Status: domain.EvidenceVerified, Line: line, Read: true, Lines: lines}
}

// evidenceContentMatches 单行内容对账（v7.5 #68）：空白归一后 Snippet 包含
// 比对 + SHA256 摘要比对（同时给出时两者都必须通过）。返回 (是否匹配,
// 不匹配原因)；Snippet/SHA256 非法（空片段/哈希格式错）按不匹配处理。
func evidenceContentMatches(line string, exp evidenceContent) (bool, string) {
	norm := normalizeEvidenceLine(line)
	if exp.Snippet != "" {
		want := normalizeEvidenceLine(exp.Snippet)
		if want == "" {
			return false, "证据片段为空"
		}
		if !strings.Contains(norm, want) {
			return false, "证据内容与引用行不符"
		}
	}
	if exp.SHA256 != "" {
		want, ok := parseSHA256Hex(exp.SHA256)
		if !ok {
			return false, "证据哈希格式无效"
		}
		if encoding.Sha256(norm) != want {
			return false, "证据摘要与引用行不符"
		}
	}
	return true, ""
}

const (
	evidenceRelocateWindow    = 30 // 行号偏移自动纠偏窗口（±30 行）
	evidenceRelocateMinLength = 8  // 参与纠偏的归一片段最小长度（防短 token 误撞）
)

// relocateEvidenceLine 在 [line-window, line+window] 范围内搜索与 exp 唯一匹配的代码行。
// 仅当 Snippet 非空、归一长度 ≥ 8 且窗口内恰有 1 行非注释代码匹配时返回 1-based 行号，否则返回 0。
func relocateEvidenceLine(file string, lines []string, citedLine int, exp evidenceContent, window int) int {
	if exp.Snippet == "" || len(lines) == 0 || window <= 0 {
		return 0
	}
	if len(normalizeEvidenceLine(exp.Snippet)) < evidenceRelocateMinLength {
		return 0
	}
	lo := citedLine - window
	if lo < 1 {
		lo = 1
	}
	hi := citedLine + window
	if hi > len(lines) {
		hi = len(lines)
	}
	found := 0
	for ln := lo; ln <= hi; ln++ {
		if ln == citedLine {
			continue
		}
		cand := lines[ln-1]
		if !isCodeEvidenceLine(file, cand) {
			continue
		}
		if ok, _ := evidenceContentMatches(cand, exp); ok {
			if found != 0 {
				return 0 // 多行匹配有歧义，保守不纠偏
			}
			found = ln
		}
	}
	return found
}

// normalizeEvidenceLine 空白归一：连续空白（含 tab/全角空格外的一般空白）
// 折叠为单个空格并去首尾——模型照抄片段时的缩进/对齐差异不算内容不符。
func normalizeEvidenceLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// parseSHA256Hex 解析证据摘要：可带 `sha256:` 前缀，大小写不敏感；必须恰为
// 64 位十六进制。
func parseSHA256Hex(s string) (string, bool) {
	s = strings.TrimSpace(strings.ToLower(s))
	s = strings.TrimPrefix(s, "sha256:")
	if len(s) != 64 {
		return "", false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return "", false
		}
	}
	return s, true
}

// appendRefOnce 去重追加（同一 file:line 只点名一次）。
func appendRefOnce(refs []EvidenceRef, seen map[string]bool, ref EvidenceRef) []EvidenceRef {
	key := ref.File + ":" + strconv.Itoa(ref.Line)
	if seen[key] {
		return refs
	}
	seen[key] = true
	return append(refs, ref)
}

// worseStatus 两态取更差（rank 小者差）。
func worseStatus(a, b domain.EvidenceStatus) domain.EvidenceStatus {
	if domain.EvidenceStatusRank(b) < domain.EvidenceStatusRank(a) {
		return b
	}
	return a
}

// dedupeStrings 保序去重（同一原因只出现一次）。
func dedupeStrings(in []string) []string {
	if len(in) < 2 {
		return in
	}
	seen := make(map[string]bool, len(in))
	out := in[:0]
	for _, s := range in {
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}
