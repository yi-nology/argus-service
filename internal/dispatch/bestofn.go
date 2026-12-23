// bestofn.go —— 同质 best-of-N 采样聚合（v3.10.0，对应 MiMo Max Mode 的审查域形态）。
//
// 语义：同一插件同 prompt 跑 N 次（高危路径 opt-in，manifest.ReviewN>1），Dispatcher
// 聚合 N 份 findings：
//   - 同一问题（指纹/规范化评语匹配）被 ≥2 份采样报告 → 「采样复现 k/n」标注
//     （置信度信号；**不上调严重度**——严重度只由模型原始输出 + 证据等级决定）；
//   - 仅 1 份采样报告且 severity=low → 「单次采样」标注（人审降权提示）；
//   - N 份互不相同的发现全部保留（漏报防线：单次出现的真问题不丢）。
//
// 铁律对齐：聚合是纯确定性代码；R5 真值表照旧只读结构化计数，N 采样的任何
// 模型自评 verdict 不参与裁决。复现计数不进 Comment——指纹（plugin.Fingerprint 由
// 评语派生）与跨轮抑制/学习环身份必须稳定，标注放结构化字段 domain.Finding.Samples，
// 由渲染层展示（v3.9.1 错账教训：标注文本入键会让身份漂移）。

package dispatch

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/oekit/pkg/mathx"

	"github.com/yi-nology/argus/internal/domain"
	"github.com/yi-nology/argus/internal/plugin"

	"github.com/oagentkit/textx/reportutil"
)

// MaxReviewN reviewN 配置上限（与 MiMo Max Mode N≈5 同量级；防配置滥用放大成本）。
const MaxReviewN = 5

// ClampReviewN 钳制 reviewN 到 [1, MaxReviewN]（0/负数 = 关闭采样，返回 1）。
// v3.82.0 引入 ekit mathx.Clamp（语义逐位一致，消除边界分支）。
func ClampReviewN(n int) int {
	return mathx.Clamp(n, 1, MaxReviewN)
}

// aggregateSamples 聚合 N 份**成功**采样结果（results 由调用方按采样序过滤，
// k=成功数；failed 为失败采样的执行状态，用于聚合状态）。
//
// 状态规则（V11 B1）：全部 completed → completed；有成功结果且存在任何
// partial/timeout/cancelled/failed → partial；全部失败 → 取 WorstStatus。
// 复现 ≥2 只写 Samples（k/n），**不再上调严重度**——严重度只由模型原始输出
// 与证据等级决定（采样次数是置信度信号，不是严重度信号）。
func aggregateSamples(n, k int, results []plugin.Result, failed []plugin.ExecutionStatus) plugin.Result {
	var findings []domain.Finding
	var verdict string
	artifacts := map[string]string{}
	notes := map[string]bool{}
	var noteOrder []string

	for _, r := range results {
		if r.Verdict != "" && verdict == "" {
			verdict = r.Verdict // R5 不读 verdict；保留首份仅供下游展示
		}
		for key, v := range r.Artifact {
			if _, dup := artifacts[key]; !dup {
				artifacts[key] = v
			}
		}
		for _, line := range strings.Split(r.Notes, "\n") {
			line = strings.TrimSpace(line)
			if line == "" || notes[line] {
				continue
			}
			notes[line] = true
			noteOrder = append(noteOrder, line)
		}
		findings = append(findings, r.Findings...)
	}

	groups := reportutil.Aggregate(findings,
		func(f domain.Finding) []string {
			// plugin.FingerprintNorm 一次规范化同时给出指纹与规范评语，免同一评语
			// 跑两遍 NormalizeComment（best-of-N 聚簇热路径）。
			fp, norm := plugin.FingerprintNorm(f.File, f.Comment, f.Line)
			return []string{"fp:" + fp, "nc:" + f.File + "|" + norm}
		},
		func(a, b domain.Finding) bool { return linesCompatible(a.Line, b.Line) },
	)

	out := plugin.Result{
		Verdict:  verdict,
		Artifact: artifacts,
		Status:   aggregateSampleStatus(results, failed),
		Coverage: aggregateSampleCoverage(results),
		Usage:    sumSampleUsage(results),
	}
	// envelope 产物（需求基线 spec / AC 判定）必须所有成功采样一致：不一致时
	// 直接剔除，让下游基线核验 fail-closed（不能拿首份采样冒充共识）。
	for _, key := range envelopeArtifactKeys {
		vals := make([]string, 0, len(results))
		missing := false
		for _, r := range results {
			v := strings.TrimSpace(r.Artifact[key])
			if v == "" {
				missing = true
				continue
			}
			vals = append(vals, v)
		}
		if len(vals) == 0 {
			continue // 全部采样都没有该产物：按模式可省略
		}
		if missing {
			delete(out.Artifact, key)
			noteOrder = append(noteOrder,
				fmt.Sprintf("%s best-of-N：%s 在采样间不一致，已剔除", plugin.DegradationMarker, key))
			continue
		}
		consensus, ok := envelopeConsensus(key, vals)
		if !ok {
			delete(out.Artifact, key)
			noteOrder = append(noteOrder,
				fmt.Sprintf("%s best-of-N：%s 在采样间不一致，已剔除", plugin.DegradationMarker, key))
			continue
		}
		out.Artifact[key] = consensus
	}
	for _, g := range groups {
		f := g.Representative
		for _, it := range g.Items[1:] { // severity 合并（与首见者取高）+ 补齐缺失可选字段
			f.Severity = plugin.HigherSeverity(f.Severity, it.Severity)
			mergeSampleFinding(&f, it)
		}
		if g.Count >= 2 {
			// 复现 ≥2：确定性可信度信号 → 复现标注（k/n），严重度不上调。
			f.Samples = strconv.Itoa(g.Count) + "/" + strconv.Itoa(n)
		} else if f.Severity == plugin.SeverityLow {
			// 仅单份采样且 low：保留（漏报防线）但标注降权提示
			f.Samples = "1/" + strconv.Itoa(n)
		}
		out.Findings = append(out.Findings, f)
	}
	if k > 0 && k < n {
		noteOrder = append(noteOrder,
			fmt.Sprintf("%s best-of-N：%d/%d 采样成功", plugin.DegradationMarker, k, n))
	}
	out.Notes = strings.Join(noteOrder, "\n")
	return out
}

// envelopeArtifactKeys 跨采样必须逐字一致的 envelope 产物（V13.1 基线核验
// 依赖；不一致时不能拿首份采样冒充共识）。
var envelopeArtifactKeys = []string{
	plugin.ArtifactComplianceReport,
	plugin.ArtifactRequirementSpec,
}

// envelopeConsensus 语义一致性判定（不比较 JSON 排版）：requirement_spec 要求
// AC 的 id→text 集合与 Ambiguous 集合完全一致；compliance_report 要求 check 的
// id→status 集合与 ScopeCreep 集合完全一致（evidence/detail 允许采样差异，取首份）。
// scope_creep / ambiguous 属于需求符合性结论的一部分，采样间不一致同样不能拿首份
// 采样冒充共识（#248）。
func envelopeConsensus(key string, vals []string) (string, bool) {
	if len(vals) == 0 {
		return "", false
	}
	switch key {
	case plugin.ArtifactRequirementSpec:
		var first plugin.RequirementSpec
		if err := json.Unmarshal([]byte(vals[0]), &first); err != nil {
			return "", false
		}
		base, baseAmb := acSet(first.ACs), normalizedTextList(first.Ambiguous)
		baseRefs := normalizedTextList(first.IssueRefs)
		for _, raw := range vals[1:] {
			var other plugin.RequirementSpec
			if err := json.Unmarshal([]byte(raw), &other); err != nil ||
				!mapsEqual(base, acSet(other.ACs)) || !slices.Equal(baseAmb, normalizedTextList(other.Ambiguous)) ||
				!slices.Equal(baseRefs, normalizedTextList(other.IssueRefs)) {
				return "", false
			}
		}
	case plugin.ArtifactComplianceReport:
		var first plugin.ComplianceReport
		if err := json.Unmarshal([]byte(vals[0]), &first); err != nil {
			return "", false
		}
		base, baseCreep := checkSet(first.Checks), scopeCreepSet(first.ScopeCreep)
		for _, raw := range vals[1:] {
			var other plugin.ComplianceReport
			if err := json.Unmarshal([]byte(raw), &other); err != nil ||
				!mapsEqual(base, checkSet(other.Checks)) || !slices.Equal(baseCreep, scopeCreepSet(other.ScopeCreep)) {
				return "", false
			}
		}
	}
	return vals[0], true
}

// normalizedTextList 文本列表的确定性归一集合（去首尾空白/折叠空白、丢弃空串、排序）。
func normalizedTextList(items []string) []string {
	out := make([]string, 0, len(items))
	for _, s := range items {
		if n := normalizeEnvelopeText(s); n != "" {
			out = append(out, n)
		}
	}
	slices.Sort(out)
	return out
}

// scopeCreepSet 需求外改动集合（file + 归一 note 的确定性排序）。
func scopeCreepSet(items []plugin.ScopeCreepItem) []string {
	out := make([]string, 0, len(items))
	for _, it := range items {
		file := strings.TrimSpace(it.File)
		note := normalizeEnvelopeText(it.Note)
		if file == "" && note == "" {
			continue
		}
		out = append(out, file+"\x00"+note)
	}
	slices.Sort(out)
	return out
}

// mergeSampleFinding 从同组其余采样补齐代表条目缺失的有效行号/可选字段
// （#253）：linesCompatible 允许代表行号 0 与后续有效行号归组，若只保留首份
// 采样则丢有效行号与 SuggestedFix/Confidence/Evidence*/Chain 等可选信息。
func mergeSampleFinding(dst *domain.Finding, src domain.Finding) {
	dst.Advisory = dst.Advisory && src.Advisory
	if dst.File == "" && src.File != "" {
		dst.File = src.File
	}
	if dst.Line <= 0 && src.Line > 0 {
		dst.Line = src.Line
	}
	if dst.Comment == "" && src.Comment != "" {
		dst.Comment = src.Comment
	}
	if dst.SuggestedFix == "" {
		dst.SuggestedFix = src.SuggestedFix
	}
	if dst.Confidence == 0 && src.Confidence > 0 {
		dst.Confidence = src.Confidence
	}
	if dst.Chain == "" {
		dst.Chain = src.Chain
	}
	if dst.Evidence == "" {
		dst.Evidence = src.Evidence
	}
	if dst.EvidenceSnippet == "" {
		dst.EvidenceSnippet = src.EvidenceSnippet
	}
	if dst.EvidenceSHA256 == "" {
		dst.EvidenceSHA256 = src.EvidenceSHA256
	}
	if !dst.Verified && src.Verified {
		dst.Verified = true
	}
}

func acSet(acs []plugin.AcceptanceCriterion) map[string]string {
	out := make(map[string]string, len(acs))
	for _, ac := range acs {
		out[strings.TrimSpace(ac.ID)] = normalizeEnvelopeText(ac.Text)
	}
	return out
}

func checkSet(checks []plugin.ACCheck) map[string]string {
	out := make(map[string]string, len(checks))
	for _, c := range checks {
		out[strings.TrimSpace(c.ID)] = strings.ToLower(strings.TrimSpace(c.Status))
	}
	return out
}

func normalizeEnvelopeText(s string) string {
	return strings.Join(strings.Fields(strings.TrimSpace(s)), " ")
}

func mapsEqual(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

// aggregateSampleCoverage 聚合覆盖证据：任一采样未报告 → nil（无法证明所有
// 采样都覆盖了范围）；否则取分母最大、分子最小、skipped 并集、truncated 任一。
func aggregateSampleCoverage(results []plugin.Result) *plugin.Coverage {
	var out *plugin.Coverage
	for _, r := range results {
		c := r.Coverage
		if c == nil {
			return nil
		}
		if out == nil {
			out = &plugin.Coverage{
				FilesTotal:    c.FilesTotal,
				FilesReviewed: c.FilesReviewed,
				FilesSkipped:  append([]string(nil), c.FilesSkipped...),
				Truncated:     c.Truncated,
			}
			continue
		}
		if c.FilesTotal > out.FilesTotal {
			out.FilesTotal = c.FilesTotal
		}
		if c.FilesReviewed < out.FilesReviewed {
			out.FilesReviewed = c.FilesReviewed
		}
		out.Truncated = out.Truncated || c.Truncated
		for _, p := range c.FilesSkipped {
			if !slices.Contains(out.FilesSkipped, p) {
				out.FilesSkipped = append(out.FilesSkipped, p)
			}
		}
	}
	return out
}

// aggregateSampleStatus 采样聚合状态（V11 B1）。
func aggregateSampleStatus(results []plugin.Result, failed []plugin.ExecutionStatus) plugin.ExecutionStatus {
	if len(results) == 0 {
		worst := plugin.ExecutionStatus("")
		for _, st := range failed {
			worst = plugin.WorstStatus(worst, st)
		}
		if worst == "" {
			return plugin.StatusFailed
		}
		return worst
	}
	worst := plugin.StatusCompleted
	for _, r := range results {
		worst = plugin.WorstStatus(worst, r.Status)
	}
	for _, st := range failed {
		worst = plugin.WorstStatus(worst, st)
	}
	if worst == plugin.StatusCompleted {
		return plugin.StatusCompleted
	}
	return plugin.StatusPartial
}

// SamplesAnnotation 渲染层复现计数标注（数据来自 domain.Finding.Samples="k/n"）。
// 返回空串 = 无采样标注（reviewN<=1 或非 low 单次样本）。
func SamplesAnnotation(f domain.Finding) string {
	k, n, ok := parseSamples(f.Samples)
	if !ok || n <= 1 {
		return ""
	}
	if k >= 2 {
		return fmt.Sprintf("（采样复现 %d/%d）", k, n)
	}
	return "（单次采样，低复现）"
}

// confidenceLowThreshold 低信心警示阈值：模型自评低于此值时渲染层加注，
// 提示审阅者对该条目降权（Cursor Bugbot"没把握就不说"的 argus 变体——
// 说了但明示把握程度）。阈值 0.7：低于"较有把握"的直觉分界。
const confidenceLowThreshold = 0.7

// ConfidenceAnnotation 渲染层信心标注（数据来自 domain.Finding.Confidence，可选）。
// 返回空串 = 未提供信心或信心充足。
func ConfidenceAnnotation(f domain.Finding) string {
	if f.Confidence <= 0 || f.Confidence >= confidenceLowThreshold {
		return ""
	}
	return fmt.Sprintf("（⚠️ 信心 %.0f%%，请自行验证）", f.Confidence*100)
}

func parseSamples(s string) (k, n int, ok bool) {
	i := strings.IndexByte(s, '/')
	if i <= 0 || i == len(s)-1 {
		return 0, 0, false
	}
	k, err1 := strconv.Atoi(s[:i])
	n, err2 := strconv.Atoi(s[i+1:])
	if err1 != nil || err2 != nil || k < 0 || n <= 0 {
		return 0, 0, false
	}
	return k, n, true
}
