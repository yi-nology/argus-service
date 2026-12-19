// r1.go —— R1 需求解析面：PR 描述/issue 分段摘要 + guardrails（AC 上限/截断/歧义收敛）。

package requirement

import (
	"context"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strings"

	"github.com/yi-nology/argus/internal/plugin"
)

// issueRefRe 从分支名/PR 描述中提取关联 issue（需求源三入口之一）。
// #219 扩展解析面：裸 #N、跨仓 owner/repo#N、GitHub/GitLab issue 完整 URL、
// Fixes/Closes/Resolves 前缀；颜色值等误匹配由 extractIssueRefs 的上下文守卫排除。
var (
	issueHashRe  = regexp.MustCompile(`([A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+)?#(\d{1,8})\b`)
	issueURLRe   = regexp.MustCompile(`https?://[^\s"'<>\])]+/(?:-/)?issues/(\d{1,8})\b`)
	issueFixesRe = regexp.MustCompile(`(?i)\b(?:fixes|closes|resolves|fixed|closed|resolved)\s*:?\s*(?:([A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+))?#?(\d{1,8})\b`)
)

// maxIssueRefs 关联 issue 数量上限（防恶意刷引用）。
const maxIssueRefs = 5

// maxACs R1 产出的验收条目上限：超限条目转 Ambiguous（R5.3 人工确认），
// 防超长需求改写出上百条 AC 拖垮 R3、也让"清单过大"显式落人工拆分。
const maxACs = 30

// maxACTextRunes 单条 AC 文本上限（字符），防 LLM 把整段原文塞进单条 AC。
const maxACTextRunes = 500

// maxDigestChunks 两级提炼时单段最多提炼的分块数（每块 bodyMax 字符）——
// 超出部分截断留痕，防恶意超长文本制造海量 LLM 调用。
const maxDigestChunks = 8

// reqSegment R1 需求源分段（PR 描述 / 各关联 issue）。
type reqSegment struct {
	label     string
	content   string
	rawChars  int
	truncated bool
}

// ParseRequirement R1：需求解析 → RequirementSpec。
// 需求源：PR 描述 / 关联 issue / 分支名 #N。LLM 失败按"需求源全缺"降级（§10.2）。
// 长度策略：单段硬上限（bodyMax×8）→ 总量 ≤ bodyMax 原文直进单次解析；
// 超过则两级提炼（R1a 按 bodyMax 分块逐块提炼要点 → 合并后进 R1 解析）。
// 任何截断/提炼路径都留痕 Ambiguous → R5.3 人工确认，绝不静默丢内容。
func (w *Workflow) ParseRequirement(ctx context.Context, task plugin.Task) (*plugin.RequirementSpec, error) {
	return parseRequirement(w, ctx, task)
}

// collectReqSegments 需求段收集：PR 标题 + PR 描述段（digestMax 硬上限截断）+
// 关联 issue 正文段（分支名 + 描述中 #N 去重封顶，issueMax×8 截断）。截断注记随段收集留痕。
func (w *Workflow) collectReqSegments(ctx context.Context, pr plugin.PRContext,
	digestMax, issueMax int) (segments []reqSegment, refs []string, truncNotes []string) {
	return collectReqSegments(w, ctx, pr, digestMax, issueMax)
}

// applyR1Guardrails 解析后卫生防线（全部留痕 → Ambiguous → R5.3 人工确认）：
// 来源缺省、sanitize 告警、issue 引用回填、截断/两级提炼留痕、空清单兜底、
// AC 条数上限（超限转 Ambiguous 不丢弃）、单条 AC 文本截断。
func (w *Workflow) applyR1Guardrails(spec *plugin.RequirementSpec, refs []string, truncNotes []string,
	digested bool, segmentCount, totalRunes int) {
	applyR1Guardrails(w, spec, refs, truncNotes, digested, segmentCount, totalRunes)
}

// digestSegment R1a：单段需求按 chunkSize 分块，逐块提炼要点后拼接（单块输出 ≤4000 字）。
// 任一块提炼失败则整段回退为截断原文，并通过 notes 留痕（→ Ambiguous → R5.3）。
func (w *Workflow) digestSegment(ctx context.Context, seg reqSegment, chunkSize int) (string, []string) {
	return digestSegment(w, ctx, seg, chunkSize)
}

type issueRefHit struct {
	pos int
	ref string // "123" 或 "owner/repo#123"
}

// extractIssueRefs 从文本提取关联 issue（#219）：#N / owner/repo#N / issue URL /
// Fixes|Closes|Resolves 前缀；保持上限与去重，颜色值（#123456）等误匹配不采信。
func extractIssueRefs(s string) []string {
	var hits []issueRefHit
	for _, m := range issueHashRe.FindAllStringSubmatchIndex(s, -1) {
		prefix := ""
		if m[2] >= 0 {
			prefix = s[m[2]:m[3]]
		}
		num := s[m[4]:m[5]]
		start := m[0]
		if prefix == "" {
			if !issueHashValidContext(s, start, num) {
				continue
			}
			hits = append(hits, issueRefHit{pos: start, ref: num})
			continue
		}
		if start > 0 && isWordByte(s[start-1]) {
			continue
		}
		hits = append(hits, issueRefHit{pos: start, ref: prefix + "#" + num})
	}
	for _, m := range issueURLRe.FindAllStringSubmatchIndex(s, -1) {
		hits = append(hits, issueRefHit{pos: m[0], ref: issueURLRef(s[m[0]:m[1]], s[m[2]:m[3]])})
	}
	for _, m := range issueFixesRe.FindAllStringSubmatchIndex(s, -1) {
		prefix := ""
		if m[2] >= 0 {
			prefix = s[m[2]:m[3]]
		}
		num := s[m[4]:m[5]]
		ref := num
		if prefix != "" {
			ref = prefix + "#" + num
		}
		hits = append(hits, issueRefHit{pos: m[0], ref: ref})
	}
	sort.SliceStable(hits, func(i, j int) bool { return hits[i].pos < hits[j].pos })
	seen := map[string]bool{}
	var out []string
	for _, h := range hits {
		if seen[h.ref] || h.ref == "0" || strings.HasSuffix(h.ref, "#0") {
			continue
		}
		seen[h.ref] = true
		out = append(out, h.ref)
		if len(out) >= maxIssueRefs {
			break
		}
	}
	return out
}

// issueURLRef 从 issue 完整 URL 提取 owner/repo#N（#240）：GitHub
// `<host>/<owner>/<repo>/issues/N`、GitLab `<host>/<namespace...>/<repo>/-/issues/N`
// （兼容无 /-/ 形态）。无法提取 owner/repo 时退回裸编号。
func issueURLRef(raw, num string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return num
	}
	path := strings.Trim(u.Path, "/")
	suffix := "/issues/" + num
	if !strings.HasSuffix(path, suffix) {
		return num
	}
	prefix := strings.TrimSuffix(strings.TrimSuffix(path, suffix), "/-")
	if i := strings.LastIndex(prefix, "/"); i > 0 {
		owner, repo := prefix[:i], prefix[i+1:]
		if owner != "" && repo != "" {
			return owner + "/" + repo + "#" + num
		}
	}
	return num
}

func isWordByte(b byte) bool {
	return b == '_' || (b >= '0' && b <= '9') || (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

// issueHashValidContext 裸 #N 的上下文守卫：排除紧邻词字符/实体/锚点，以及
// CSS 颜色值上下文（如 color: #123456）与引号包裹的色值。
func issueHashValidContext(s string, start int, num string) bool {
	if start > 0 {
		switch s[start-1] {
		case '&', '/', '#', '_', '-', '.', '\\':
			return false
		}
		if isWordByte(s[start-1]) {
			return false
		}
	}
	if len(num) == 3 || len(num) == 4 || len(num) == 6 || len(num) == 8 {
		lineStart := strings.LastIndexByte(s[:start], '\n') + 1
		prefix := strings.ToLower(strings.TrimSpace(s[lineStart:start]))
		if prefix != "" {
			last := prefix[len(prefix)-1]
			if last == ':' || last == '=' || last == '(' || last == ',' {
				return false
			}
			for _, prop := range []string{"color", "background", "border", "fill", "stroke", "outline"} {
				if strings.HasSuffix(prefix, prop) || strings.HasSuffix(prefix, prop+":") {
					return false
				}
			}
		}
		if start > 0 && (s[start-1] == '"' || s[start-1] == '\'') {
			return false
		}
	}
	return true
}

// reqRefText 关联 issue 引用的检索文本：分支名 + PR 标题 + 描述（标题常写 fixes #N）。
func reqRefText(pr plugin.PRContext) string {
	return pr.HeadBranch + " " + pr.Title + " " + pr.Body
}

func refs2source(refs []string) string {
	if len(refs) == 0 {
		return ""
	}
	parts := make([]string, 0, len(refs))
	for _, r := range refs {
		if strings.Contains(r, "#") {
			parts = append(parts, "issue "+r)
		} else {
			parts = append(parts, "issue #"+r)
		}
	}
	return strings.Join(parts, ",")
}

func renderACs(spec *plugin.RequirementSpec) string {
	var b strings.Builder
	if spec.Source != "" {
		fmt.Fprintf(&b, "需求来源：%s\n", spec.Source)
	}
	for _, ac := range spec.ACs {
		fmt.Fprintf(&b, "%s: %s\n", ac.ID, ac.Text)
	}
	if len(spec.Ambiguous) > 0 {
		b.WriteString("模糊点（改写不了，判定时如无法核实请给 unverifiable）：\n")
		for _, a := range spec.Ambiguous {
			fmt.Fprintf(&b, "- %s\n", a)
		}
	}
	return b.String()
}
