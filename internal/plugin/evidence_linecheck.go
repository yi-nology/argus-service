package plugin

import (
	"path/filepath"
	"strings"
)

// isCodeEvidenceLine 轻量语义校验（#68，不引入 LLM）：引用行必须非空且不是
// 纯注释行——指向空行/注释行的证据不再能拿 verified（引用可定位 ≠ 内容属实）。
// 判定刻意保守：只认行首注释前缀，注释符出现在行中就当代码（宁可漏判）。
func isCodeEvidenceLine(path, line string) bool {
	t := strings.TrimSpace(line)
	if t == "" {
		return false
	}
	switch {
	case strings.HasPrefix(t, "//"), strings.HasPrefix(t, "/*"),
		strings.HasPrefix(t, "*/"), strings.HasPrefix(t, "<!--"):
		return false
	case strings.HasPrefix(t, "*"):
		// 块注释续行（`* 说明` / `*/`）；`*p`、`*foo` 是解引用代码。
		return len(t) > 1 && t[1] != ' ' && t[1] != '\t' && t[1] != '/'
	case strings.HasPrefix(t, "#"):
		// C 预处理器是代码不是注释；其余语言行首 # 视为注释（shell/python/yaml）。
		return isCPreprocessorLine(path, t)
	case strings.HasPrefix(t, "--"):
		// SQL/Lua 注释（`-- 说明` / `--`）；`--x` 是自减表达式。
		return len(t) > 2 && t[2] != ' ' && t[2] != '-'
	case strings.HasPrefix(t, ";"):
		// asm/lisp/ini 行首分号注释（主流语言里行首分号不是有效语句）。
		return false
	}
	return true
}

// isCPreprocessorLine 行首 # 是否为 C/C++ 预处理指令（是 → 代码行）。
func isCPreprocessorLine(path, t string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".c", ".h", ".cc", ".cpp", ".cxx", ".hpp", ".hxx", ".m", ".mm", ".cu", ".cuh":
	default:
		return false
	}
	directives := []string{
		"#include", "#define", "#if", "#ifdef", "#ifndef", "#else", "#elif",
		"#endif", "#pragma", "#error", "#warning", "#undef", "#line", "#import",
	}
	for _, d := range directives {
		if t == d || strings.HasPrefix(t, d+" ") || strings.HasPrefix(t, d+"\t") ||
			strings.HasPrefix(t, d+"<") || strings.HasPrefix(t, d+"\"") {
			return true
		}
	}
	return false
}
