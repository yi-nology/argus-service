// scriptgraph_alias.go —— JS/TS 非相对 import 解析：tsconfig paths 与
// workspace package.json 入口映射（monorepo 跨包依赖，v2026-12-18）。
//
// 背景：resolveJSRel 只认相对路径；真实前端仓（pnpm workspace + tsconfig
// paths，如 kylin-compute-console）跨包依赖全部走 `@kcc/api-client` 这类
// 别名/包名，导致改 packages/api-client 对 console-web/plugin 零边。
// 本层只读配置、纯词法、永不报错：配置缺失/坏 JSON 退回原有相对解析。

package impactview

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// jsImportResolver 别名规则集（按匹配优先级排序：精确 > 更长前缀 > 字典序）。
type jsImportResolver struct {
	rules []jsImportRule
}

type jsImportRule struct {
	pattern  string // 原始模式（可含一个 *）
	prefix   string // * 之前片段（无 * 时=pattern）
	suffix   string // * 之后片段
	wildcard bool
	targets  []string // 仓库相对路径（可含 *），按配置顺序
}

// resolveAlias 非相对 spec → 仓内文件（相对 spec 返回空，由 resolveJSRel 处理）。
func (r *jsImportResolver) resolveAlias(spec string, files map[string]bool) string {
	if r == nil || spec == "" || strings.HasPrefix(spec, ".") || strings.HasPrefix(spec, "/") {
		return ""
	}
	for _, rule := range r.rules {
		capture := ""
		if rule.wildcard {
			if len(spec) < len(rule.prefix)+len(rule.suffix) ||
				!strings.HasPrefix(spec, rule.prefix) || !strings.HasSuffix(spec, rule.suffix) {
				continue
			}
			capture = spec[len(rule.prefix) : len(spec)-len(rule.suffix)]
		} else if spec != rule.pattern {
			continue
		}
		for _, t := range rule.targets {
			cand := t
			if rule.wildcard {
				cand = strings.Replace(t, "*", capture, 1)
			}
			if p := matchJSFile(cand, files); p != "" {
				return p
			}
		}
	}
	return ""
}

// resolveJSImport JS/TS import spec → 仓内文件：相对路径优先，再走别名解析。
func resolveJSImport(relFile, spec string, files map[string]bool, res *jsImportResolver) string {
	if p := resolveJSRel(relFile, spec, files); p != "" {
		return p
	}
	return res.resolveAlias(spec, files)
}

// matchJSFile 候选文件命中（显式文件 / 补扩展名 / 目录 index）。
func matchJSFile(c string, files map[string]bool) string {
	c = filepath.ToSlash(filepath.Clean(c))
	if c == "." || strings.HasPrefix(c, "..") || strings.HasPrefix(c, "/") {
		return ""
	}
	for _, cand := range []string{
		c, c + ".js", c + ".mjs", c + ".cjs", c + ".ts", c + ".tsx",
		c + ".jsx", c + ".vue",
		filepath.Join(c, "index.js"), filepath.Join(c, "index.mjs"),
		filepath.Join(c, "index.ts"), filepath.Join(c, "index.tsx"),
		filepath.Join(c, "index.jsx"), filepath.Join(c, "index.vue"),
	} {
		cand = filepath.ToSlash(filepath.Clean(cand))
		if files[cand] {
			return cand
		}
	}
	return ""
}

// buildJSImportResolver 扫描 tsconfig*.json（compilerOptions.paths/baseUrl）
// 与 workspace package.json（name/main/module/types/exports）建立别名规则。
// 预算内 best-effort：坏配置/超时/超量跳过，不阻断词法图。
func buildJSImportResolver(dir string, files map[string]bool, deadline time.Time) *jsImportResolver {
	r := &jsImportResolver{}
	seen := map[string]bool{}
	configs := 0
	const maxConfigs = 256

	addRule := func(pattern, baseDir string, targets []string) {
		if pattern == "" || len(targets) == 0 {
			return
		}
		rule := jsImportRule{pattern: pattern}
		if i := strings.IndexByte(pattern, '*'); i >= 0 {
			if strings.Contains(pattern[i+1:], "*") {
				return // 多通配不支持（宁缺勿滥）
			}
			rule.wildcard = true
			rule.prefix, rule.suffix = pattern[:i], pattern[i+1:]
		} else {
			rule.prefix = pattern
		}
		for _, t := range targets {
			t = strings.TrimSpace(strings.TrimPrefix(t, "./"))
			if t == "" || filepath.IsAbs(t) {
				continue
			}
			joined := t
			if baseDir != "" && baseDir != "." {
				joined = filepath.ToSlash(filepath.Join(baseDir, t))
			}
			joined = filepath.ToSlash(filepath.Clean(joined))
			if joined == "." || strings.HasPrefix(joined, "..") {
				continue
			}
			if !rule.wildcard {
				if matchJSFile(joined, files) == "" {
					continue
				}
			}
			rule.targets = append(rule.targets, joined)
		}
		if len(rule.targets) == 0 {
			return
		}
		key := pattern + "\x00" + strings.Join(rule.targets, "\x00")
		if seen[key] {
			return
		}
		seen[key] = true
		r.rules = append(r.rules, rule)
	}

	_ = filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if time.Now().After(deadline) {
			return filepath.SkipAll
		}
		if d.IsDir() {
			if path != dir {
				switch d.Name() {
				case ".git", "vendor", "node_modules", ".zcode":
					return filepath.SkipDir
				}
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil // 符号链接/设备不读（#333 同口径：不跟随链接出仓）
		}
		name := d.Name()
		if !isTSConfigName(name) && name != "package.json" {
			return nil
		}
		if configs >= maxConfigs {
			return nil
		}
		b, ok := readScriptFile(path)
		if !ok {
			return nil
		}
		configs++
		rel, rerr := filepath.Rel(dir, path)
		if rerr != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if isTSConfigName(name) {
			cfg, ok := parseTSConfigPaths(b)
			if !ok {
				return nil
			}
			baseDir := filepath.ToSlash(filepath.Dir(rel))
			if cfg.baseURL != "" {
				if filepath.IsAbs(cfg.baseURL) {
					return nil
				}
				baseDir = filepath.ToSlash(filepath.Clean(filepath.Join(baseDir, cfg.baseURL)))
			}
			if baseDir == "." {
				baseDir = ""
			}
			pats := make([]string, 0, len(cfg.paths))
			for pat := range cfg.paths {
				pats = append(pats, pat)
			}
			sort.Strings(pats)
			for _, pat := range pats {
				addRule(pat, baseDir, cfg.paths[pat])
			}
			return nil
		}
		// package.json：name → 入口（main/module/types/exports）。
		pname, entries := parsePackageEntry(b)
		if pname == "" {
			return nil
		}
		pkgDir := filepath.ToSlash(filepath.Dir(rel))
		if pkgDir == "." {
			pkgDir = ""
		}
		for sub, paths := range entries {
			pat := pname
			if sub != "" && sub != "." {
				pat = pname + "/" + strings.TrimPrefix(strings.TrimPrefix(sub, "./"), "/")
			}
			targets := make([]string, 0, len(paths))
			for _, p := range paths {
				p = strings.TrimPrefix(p, "./")
				if pkgDir != "" {
					p = filepath.ToSlash(filepath.Join(pkgDir, p))
				}
				targets = append(targets, p)
			}
			addRule(pat, "", targets)
		}
		return nil
	})

	if len(r.rules) == 0 {
		return nil
	}
	sort.SliceStable(r.rules, func(i, j int) bool {
		a, b := r.rules[i], r.rules[j]
		if a.wildcard != b.wildcard {
			return !a.wildcard
		}
		if len(a.prefix) != len(b.prefix) {
			return len(a.prefix) > len(b.prefix)
		}
		return a.pattern < b.pattern
	})
	return r
}

func isTSConfigName(name string) bool {
	return name == "tsconfig.json" ||
		(strings.HasPrefix(name, "tsconfig.") && strings.HasSuffix(name, ".json"))
}

type tsConfigPaths struct {
	baseURL string
	paths   map[string][]string
}

// parseTSConfigPaths 解析 tsconfig 的 compilerOptions.paths/baseUrl（容忍 JSONC）。
func parseTSConfigPaths(b []byte) (tsConfigPaths, bool) {
	clean := stripJSONC(b)
	var cfg struct {
		CompilerOptions struct {
			BaseURL string              `json:"baseUrl"`
			Paths   map[string][]string `json:"paths"`
		} `json:"compilerOptions"`
	}
	if err := json.Unmarshal(clean, &cfg); err != nil || len(cfg.CompilerOptions.Paths) == 0 {
		return tsConfigPaths{}, false
	}
	return tsConfigPaths{
		baseURL: cfg.CompilerOptions.BaseURL,
		paths:   cfg.CompilerOptions.Paths,
	}, true
}
