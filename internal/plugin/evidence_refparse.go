// evidence_refparse.go —— Evidence 引用解析（file:line / 行范围 / 扩展名/无扩展名路径）。
package plugin

import (
	"regexp"
	"strconv"
	"strings"
)

// EvidenceRef 从 Claim.Evidence 文本解析的 file:line 代码证据引用。
type EvidenceRef struct {
	File string // 仓库相对路径（改动集内/触达集内可校验）
	Line int    // 行号（1-based；0 = 解析失败）
	// EndLine 行号范围终点（> Line 才生效；0/等于 Line = 单行引用）。
	// 生产评审记录常见 file:16-46 形态：片段可能落在范围内任意一行，
	// 内容对账须按范围扫描，不能只比起始行（否则真实片段被误判不符）。
	EndLine int
}

// evidenceRefRe file:line[-end] 引用正则：支持 `path/to/file.go:123`、行范围
// `path:16-46`、任意扩展名（Dockerfile.aarch64 等）与带 `/` 的无扩展名路径
// （dockerfile-pipeline:28-29 / bpf_makefile:74），含中文路径；同时不把紧贴
// ASCII 路径前的中文叙述词粘连进来（如「改动侧src/foo.go:12」仍只取 src/foo.go:12）。
var evidenceRefRe = regexp.MustCompile(
	"`" + `([^` + "`" + `\s]+?:\d{1,6}(?:-\d{1,6})?)` + "`" +
		`|([\w.][\w./\p{Han}\-+]+:\d{1,6}(?:-\d{1,6})?)` +
		`|(?:^|[\s"'%(\[（【、，；：])([\p{Han}][\p{Han}0-9._-]*/[\w\p{Han}./\-+]+:\d{1,6}(?:-\d{1,6})?)`,
)

// evidenceAnchorRangeRe / evidenceAnchorRe 归一 GitHub 风格行号锚点
// （src/a.go#L12、src/a.go:L12、src/a.go#L12-L15）为 :12 / :12-15。
var (
	evidenceAnchorRangeRe = regexp.MustCompile(`(?i)(?:#|:)L(\d+)-L(\d+)`)
	evidenceAnchorRe      = regexp.MustCompile(`(?i)(?:#|:)L(\d+)`)
)

func normalizeEvidenceLineAnchors(s string) string {
	s = evidenceAnchorRangeRe.ReplaceAllString(s, ":$1-$2")
	s = evidenceAnchorRe.ReplaceAllString(s, ":$1")
	return s
}

// ParseEvidenceRefs 从 Claim.Evidence 自由文本解析全部 file:line 引用。
// 自由文本里可含叙述（"改动侧 file.go:12 与消费侧 x.go:34 不一致"）。
// 返回空切片 = 无 file:line 形态引用（可能是纯文字差距说明）。
func ParseEvidenceRefs(s string) []EvidenceRef {
	if s == "" {
		return nil
	}
	s = normalizeEvidenceLineAnchors(s)
	matches := evidenceRefRe.FindAllStringSubmatch(s, -1)
	seen := map[string]bool{}
	var refs []EvidenceRef
	for _, m := range matches {
		raw := ""
		for _, g := range m[1:] {
			if g != "" {
				raw = g
				break
			}
		}
		if raw == "" {
			continue
		}
		ref := parseOneRef(raw)
		if ref == nil || seen[raw] {
			continue
		}
		seen[raw] = true
		refs = append(refs, *ref)
	}
	return refs
}

// parseOneRef "path/to/file.go:123" / "path:12-15" → EvidenceRef。
func parseOneRef(s string) *EvidenceRef {
	idx := strings.LastIndexByte(s, ':')
	if idx <= 0 {
		return nil
	}
	file := normalizeEvidenceRefPath(s[:idx])
	if !looksLikeEvidencePath(file) {
		return nil
	}
	line, end := parseEvidenceLineRange(s[idx+1:])
	if line <= 0 {
		return nil
	}
	return &EvidenceRef{File: file, Line: line, EndLine: end}
}

// parseEvidenceLineRange 解析 "12" / "12-15" 行号（无效/倒置范围按解析失败
// 或丢弃终点处理：起点必须有效，终点仅在 > 起点且合法时生效）。
func parseEvidenceLineRange(raw string) (line, end int) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, 0
	}
	if i := strings.IndexByte(raw, '-'); i >= 0 {
		line, _ = strconv.Atoi(raw[:i])
		end, _ = strconv.Atoi(raw[i+1:])
		if line <= 0 {
			return 0, 0
		}
		if end <= line {
			end = 0
		}
		return line, end
	}
	line, _ = strconv.Atoi(raw)
	if line <= 0 {
		return 0, 0
	}
	return line, 0
}

// normalizeEvidenceRefPath 去掉路径装饰符与 ./ 前缀（与 requirement 侧证据
// 路径归一化同口径：模型常写 `path:1`、./path:1）。
func normalizeEvidenceRefPath(p string) string {
	p = strings.TrimSpace(p)
	p = strings.Trim(p, "`'\"“”")
	p = strings.TrimPrefix(p, "./")
	p = strings.TrimPrefix(p, "/")
	return strings.TrimSpace(p)
}

// looksLikeEvidencePath 过滤自由文本里的伪 token（12:30、host:8080、URL等）：
// 只接受带 `/` 的路径、带扩展名的文件、或已知无扩展名工程文件名。
func looksLikeEvidencePath(p string) bool {
	if p == "" || strings.ContainsAny(p, " \t\r\n") || strings.Contains(p, "://") ||
		strings.Contains(p, "..") || strings.HasPrefix(p, "//") ||
		strings.HasSuffix(p, "/") || strings.HasSuffix(p, ".") {
		return false
	}
	base := p
	if i := strings.LastIndexByte(base, '/'); i >= 0 {
		base = base[i+1:]
	}
	if base == "" || base == "." || base == ".." {
		return false
	}
	if strings.Contains(p, "/") {
		return true
	}
	if dot := strings.LastIndexByte(base, '.'); dot > 0 && dot < len(base)-1 {
		ext := base[dot+1:]
		for i := 0; i < len(ext); i++ {
			c := ext[i]
			if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-') {
				return false
			}
		}
		return true
	}
	lower := strings.ToLower(base)
	switch lower {
	case "makefile", "dockerfile", "jenkinsfile", "vagrantfile", "gemfile", "rakefile",
		"procfile", "brewfile", "justfile", "taskfile", "build", "workspace",
		"license", "readme", "changelog", "authors", "owners", "version", "notice",
		"contributors", "maintainers", "codeowners", "patents", "install", "news",
		"copying", "governance", "security", "funding":
		return true
	}
	return strings.HasPrefix(lower, "dockerfile") || strings.HasSuffix(lower, "makefile")
}
