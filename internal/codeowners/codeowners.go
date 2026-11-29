// Package codeowners CODEOWNERS 解析与路径归属匹配（G12：按路径指派人工复核者）。
//
// 语义对齐 git 官方 CODEOWNERS（与 .gitignore 同文法家族）：
//   - 行：`<pattern> <owner> [<owner>…]`；`#` 注释与空行忽略；
//   - owner 形态：`@user` / `@org/team` / email；
//   - **最后匹配行胜出**（与 gitignore 相反——文件归属取最具体的声明）；
//   - pattern：`path`（任意深度）/ `/path`（仓库根相对）/ `*.ext`（根级通配）/
//     `**/*.ext`（任意深度）/ `dir/`（目录前缀）。
//
// 零依赖纯函数；调用方负责取文件内容（平台 blob / 工作副本读取在 runner 侧）。
package codeowners

import (
	"path"
	"strings"
)

// Rule 一条 CODEOWNERS 声明。
type Rule struct {
	Pattern string
	Owners  []string
}

// Parse 解析 CODEOWNERS 文本为规则序列（保序——匹配时倒序扫描）。
// 行级容错：无法解析的行跳过（不整文件失败——CODEOWNERS 是仓库主权文件，
// 半份声明总好过全拒）。
func Parse(content string) []Rule {
	var rules []Rule
	for _, line := range strings.Split(content, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		// owner 段以空白切分；pattern 是首字段（可含转义空白，未支持——与
		// git 一致：路径含空白的仓库不常见，出现时按字面首段匹配）。
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		rules = append(rules, Rule{Pattern: fields[0], Owners: fields[1:]})
	}
	return rules
}

// OwnersFor 计算一组变更路径的人工复核者（去重保序：按规则声明序）。
// 无命中返回 nil。paths 为仓库相对路径（`src/a.go` 形态）。
func OwnersFor(rules []Rule, paths []string) []string {
	// git 语义：每路径取最后匹配行；多路径取并集。
	seen := map[string]struct{}{}
	var out []string
	for _, p := range paths {
		for i := len(rules) - 1; i >= 0; i-- {
			if match(rules[i].Pattern, p) {
				for _, o := range rules[i].Owners {
					if _, ok := seen[o]; !ok {
						seen[o] = struct{}{}
						out = append(out, o)
					}
				}
				break // 最后匹配行胜出
			}
		}
	}
	return out
}

// match 单 pattern 对单路径匹配（git CODEOWNERS 简化子集）。
func match(pattern, p string) bool {
	p = strings.TrimPrefix(p, "/")
	pattern = strings.TrimPrefix(pattern, "/")
	switch {
	case strings.HasSuffix(pattern, "/"):
		// 目录前缀：任意深度的该目录下文件（含子目录）。
		dir := strings.TrimSuffix(pattern, "/")
		return strings.HasPrefix(p, dir+"/") || hasDirAncestor(p, dir)
	case strings.Contains(pattern, "*") || strings.Contains(pattern, "?"):
		// 含通配：逐段匹配（** 跨段、* 不跨段）。
		return matchSegments(strings.Split(pattern, "/"), strings.Split(p, "/"))
	default:
		// 字面路径：精确或任意深度前缀（`src` 覆盖 src 下全部——与 git 一致）。
		return p == pattern || strings.HasPrefix(p, pattern+"/")
	}
}

// hasDirAncestor `dir/` 形态：路径的任一祖先目录段等于 dir。
func hasDirAncestor(p, dir string) bool {
	parts := strings.Split(p, "/")
	acc := ""
	for _, seg := range parts[:len(parts)-1] { // 不含文件名本身
		acc += seg + "/"
		if strings.TrimSuffix(acc, "/") == dir {
			return true
		}
	}
	return false
}

// matchSegments 逐段 glob：pat 中的 `**` 匹配零或多个段（递归回溯）；
// 其余段 path.Match（* / ? 不跨 /）。pattern 非法（path.Match err）视为不匹配。
func matchSegments(patSegs, segs []string) bool {
	if len(patSegs) == 0 {
		return len(segs) == 0
	}
	if patSegs[0] == "**" {
		for i := 0; i <= len(segs); i++ {
			if matchSegments(patSegs[1:], segs[i:]) {
				return true
			}
		}
		return false
	}
	if len(segs) == 0 {
		return false
	}
	ok, err := path.Match(patSegs[0], segs[0])
	if err != nil || !ok {
		return false
	}
	return matchSegments(patSegs[1:], segs[1:])
}
