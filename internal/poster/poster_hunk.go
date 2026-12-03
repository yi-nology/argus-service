// poster_hunk.go —— unified diff 新侧合法行号解析与平台自审错误识别。
package poster

import (
	"strconv"
	"strings"
)

// parseDiffHunkLines 解析 unified diff 全文（diff.Text），返回每个新侧文件路径
// 对应的合法可评论行号集合（上下文行与 '+' 新增行均合法；'-' 删除行与 /dev/null 忽略）。
func parseDiffHunkLines(diffText string) map[string]map[int]struct{} {
	if strings.TrimSpace(diffText) == "" {
		return nil
	}
	res := map[string]map[int]struct{}{}
	var curFile string
	inHunk := false
	newLine := 0

	for _, rawLine := range strings.Split(diffText, "\n") {
		line := strings.TrimSuffix(rawLine, "\r")
		switch {
		case strings.HasPrefix(line, "diff --git "):
			curFile = ""
			inHunk = false
		case strings.HasPrefix(line, "+++ "):
			inHunk = false
			p := strings.TrimSpace(strings.TrimPrefix(line, "+++ "))
			if p == "/dev/null" {
				curFile = ""
				continue
			}
			// 兼容 "+++ b/foo/bar.go" 与带 tab 时间戳后缀及引号路径
			if idx := strings.IndexByte(p, '\t'); idx > 0 {
				p = p[:idx]
			}
			p = strings.Trim(p, `"`)
			p = strings.TrimPrefix(p, "b/")
			p = strings.TrimPrefix(p, "./")
			curFile = p
		case strings.HasPrefix(line, "@@ "):
			if curFile == "" {
				inHunk = false
				continue
			}
			start, ok := parseHunkNewStart(line)
			if !ok {
				inHunk = false
				continue
			}
			newLine = start
			inHunk = true
			if res[curFile] == nil {
				res[curFile] = map[int]struct{}{}
			}
		case inHunk && curFile != "":
			if strings.HasPrefix(line, `\`) {
				// "\ No newline at end of file" 不推进任何行号
				continue
			}
			if strings.HasPrefix(line, "-") {
				// 删除行只属于旧侧，不推进新侧行号
				continue
			}
			if strings.HasPrefix(line, "+") || strings.HasPrefix(line, " ") || line == "" {
				res[curFile][newLine] = struct{}{}
				newLine++
			}
		}
	}
	return res
}

// parseHunkNewStart 从 "@@ -a,b +c,d @@" 中提取新侧起始行号 c。
func parseHunkNewStart(header string) (int, bool) {
	plusIdx := strings.Index(header, " +")
	if plusIdx < 0 {
		return 0, false
	}
	rest := header[plusIdx+2:]
	end := strings.IndexAny(rest, ", ")
	if end < 0 {
		return 0, false
	}
	n, err := strconv.Atoi(rest[:end])
	if err != nil || n <= 0 {
		return 0, false
	}
	return n, true
}

// isSelfReviewError 识别各代码托管平台“PR 作者本人不可提交审批/阻断评审”的策略限制错误。
// 只有真实命中该类错误才应降级为 COMMENT 并附自审说明；普通 422 行号错误严禁误报为同作者限制。
func isSelfReviewError(err error) bool {
	if err == nil {
		return false
	}
	low := strings.ToLower(err.Error())
	for _, kw := range []string{
		"own pull",
		"your own",
		"reject your own",
		"approve your own",
		"review your own",
		"can not approve your own",
		"cannot approve your own",
		"author cannot",
		"self-approval",
		"self review",
	} {
		if strings.Contains(low, kw) {
			return true
		}
	}
	return false
}
