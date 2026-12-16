// trace_match.go —— 追溯链测试 stem 配对（issue #220）：AC 文本词边界命中、
// 代码文件路径跨命名风格（snake/kebab/camel）归一化匹配；纯函数无 IO。
package plugin

import (
	"path"
	"strings"
	"unicode"
)

// matchesStemText AC 文本词边界命中测试 stem（_ 视为标识符字符，
// 防 user 命中 user_service；- . / 空白等为边界）。
func matchesStemText(text, stem string) bool {
	return containsIdentWordFold(text, stem)
}

// matchesStemFiles 证据代码文件命中测试 stem：
//  1. 词边界命中（auth/user.go、auth/user-api.ts、web/user/util.go）；
//  2. 归一化基名/目录段相等（跨 snake/kebab/camel：UserCard↔user-card、
//     user_service↔userService），不把 user 误配 user_service/superuser。
func matchesStemFiles(files []string, stem string) bool {
	key := normalizeName(stem)
	if key == "" {
		return false
	}
	for _, f := range files {
		clean := normalizeRepoPath(f)
		if clean == "" {
			continue
		}
		base := path.Base(clean)
		bstem, _ := splitBaseExt(base)
		// 先比基名（去扩展名）：避免 stem "go"/"py" 这类词经扩展名误命中所有文件。
		if containsIdentWordFold(bstem, stem) || normalizeName(bstem) == key {
			return true
		}
		if dir := path.Dir(clean); dir != "." && dir != "/" {
			if containsIdentWordFold(dir, stem) {
				return true
			}
			for _, seg := range strings.Split(dir, "/") {
				if normalizeName(seg) == key {
					return true
				}
			}
		}
	}
	return false
}

// containsIdentWordFold 大小写不敏感的词边界匹配：word 两侧不得紧邻 ASCII
// 标识符字符（字母/数字/下划线）；其余字节（/ - . 空白 CJK 等）视为边界。
func containsIdentWordFold(s, word string) bool {
	if word == "" {
		return false
	}
	ls, lw := strings.ToLower(s), strings.ToLower(word)
	for i := 0; ; {
		j := strings.Index(ls[i:], lw)
		if j < 0 {
			return false
		}
		j += i
		head := j == 0 || !isIdentByte(ls[j-1])
		tail := j+len(lw) == len(ls) || !isIdentByte(ls[j+len(lw)])
		if head && tail {
			return true
		}
		i = j + 1
	}
}

func isIdentByte(b byte) bool {
	return b == '_' ||
		(b >= '0' && b <= '9') ||
		(b >= 'a' && b <= 'z') ||
		(b >= 'A' && b <= 'Z')
}

// normalizeName 归一化跨命名风格的名字：小写并去掉分隔符（UserCard/user-card/user_card → usercard）。
func normalizeName(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}
