// scriptgraph_alias_cfg.go —— package.json 入口与 JSONC 清洗辅助（v2026-12-18）。

package impactview

import (
	"encoding/json"
	"sort"
	"strings"
)

// parsePackageEntry 提取包名与入口映射（key 为 exports 子路径，""/"." 为包根）。
func parsePackageEntry(b []byte) (string, map[string][]string) {
	var pkg struct {
		Name    string          `json:"name"`
		Main    string          `json:"main"`
		Module  string          `json:"module"`
		Types   string          `json:"types"`
		Exports json.RawMessage `json:"exports"`
	}
	if err := json.Unmarshal(b, &pkg); err != nil || pkg.Name == "" {
		return "", nil
	}
	out := map[string][]string{}
	var root []string
	for _, p := range []string{pkg.Main, pkg.Module, pkg.Types} {
		if p != "" {
			root = append(root, p)
		}
	}
	if len(root) > 0 {
		out["."] = root
	}
	if len(pkg.Exports) > 0 {
		var raw any
		if json.Unmarshal(pkg.Exports, &raw) == nil {
			switch v := raw.(type) {
			case string:
				out["."] = appendUnique(out["."], v)
			case map[string]any:
				// 顶层若全是条件键（types/import/require/default）则视为根导出条件
				keys := make([]string, 0, len(v))
				for k := range v {
					keys = append(keys, k)
				}
				sort.Strings(keys)
				if hasExportConditionKey(keys) {
					for _, p := range exportConditionTargets(v) {
						out["."] = appendUnique(out["."], p)
					}
				}
				// 子路径导出
				for _, k := range keys {
					if k == "." || strings.HasPrefix(k, "./") {
						for _, p := range exportValueTargets(v[k]) {
							out[k] = appendUnique(out[k], p)
						}
					}
				}
			}
		}
	}
	if len(out) == 0 {
		out["."] = []string{"src/index.ts", "index.ts"}
	}
	return pkg.Name, out
}

func hasExportConditionKey(keys []string) bool {
	for _, k := range keys {
		switch k {
		case "types", "import", "require", "default", "module", "node", "browser":
			return true
		}
	}
	return false
}

func exportValueTargets(v any) []string {
	switch x := v.(type) {
	case string:
		return []string{x}
	case map[string]any:
		return exportConditionTargets(x)
	}
	return nil
}

func exportConditionTargets(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var out []string
	for _, k := range keys {
		switch k {
		case "types", "import", "require", "default", "module", "node", "browser":
			out = append(out, exportValueTargets(m[k])...)
		}
	}
	return out
}

// stripJSONC 去 //、/* */ 注释与尾逗号（字符串内容原样保留）。
func stripJSONC(b []byte) []byte {
	out := make([]byte, 0, len(b))
	inStr, esc := false, false
	for i := 0; i < len(b); i++ {
		c := b[i]
		if inStr {
			out = append(out, c)
			if esc {
				esc = false
			} else if c == '\\' {
				esc = true
			} else if c == '"' {
				inStr = false
			}
			continue
		}
		switch {
		case c == '"':
			inStr = true
			out = append(out, c)
		case c == '/' && i+1 < len(b) && b[i+1] == '/':
			for i < len(b) && b[i] != '\n' {
				i++
			}
			if i < len(b) {
				out = append(out, b[i])
			}
		case c == '/' && i+1 < len(b) && b[i+1] == '*':
			i += 2
			for i+1 < len(b) && !(b[i] == '*' && b[i+1] == '/') {
				i++
			}
			i++
		default:
			out = append(out, c)
		}
	}
	// 尾逗号：去掉 , 后紧跟 } 或 ]（忽略空白）——在字符串之外
	out = stripTrailingCommas(out)
	return out
}

func stripTrailingCommas(b []byte) []byte {
	out := make([]byte, 0, len(b))
	inStr, esc := false, false
	for i := 0; i < len(b); i++ {
		c := b[i]
		if inStr {
			out = append(out, c)
			if esc {
				esc = false
			} else if c == '\\' {
				esc = true
			} else if c == '"' {
				inStr = false
			}
			continue
		}
		if c == '"' {
			inStr = true
			out = append(out, c)
			continue
		}
		if c == ',' {
			j := i + 1
			for j < len(b) && (b[j] == ' ' || b[j] == '\t' || b[j] == '\n' || b[j] == '\r') {
				j++
			}
			if j < len(b) && (b[j] == '}' || b[j] == ']') {
				continue
			}
		}
		out = append(out, c)
	}
	return out
}
