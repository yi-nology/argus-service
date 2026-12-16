// trace_testmap.go —— 追溯链测试面识别与配对（issue #220）。
//
// 语言/栈测试文件识别（Go / JS-TS / Python / Shell / JVM / .NET / Ruby / PHP /
// Rust / C-C++ / Swift / Scala / Elixir / Dart / Lua / R / YAML / BDD 等）、
// 测试名 stem 提取、词边界/跨命名风格配对；纯函数无 IO，供 trace.go 调用。
package plugin

import (
	"path"
	"strings"
	"unicode"
)

// 测试目录约定：整段相等才算（避免 contest/、testdata/ 误判为测试面）。
var testDirSegments = map[string]bool{
	"test": true, "tests": true, "__tests__": true,
}

// 测试支撑/夹具目录：计入测试面但不参与 stem 配对（宁漏勿错，不猜归属）。
var testSupportSegments = map[string]bool{
	"testdata": true, "__fixtures__": true, "fixtures": true,
	"__snapshots__": true, "__mocks__": true, "mocks": true,
}

// 支撑文件名（剥装饰后的 stem）：conftest/helper/utils 等不产出配对名。
var testStemDenylist = map[string]bool{
	"conftest": true, "__init__": true, "init": true, "setup": true, "teardown": true,
	"helper": true, "helpers": true, "test_helper": true, "test_helpers": true,
	"spec_helper": true, "rails_helper": true, "util": true, "utils": true,
	"common": true, "fixture": true, "fixtures": true, "mock": true, "mocks": true,
	"test": true, "tests": true,
}

// JS/TS 测试文件可接受的扩展名（.test./.spec./.cy. 装饰后）。
var jsTestExts = map[string]bool{
	".js": true, ".jsx": true, ".ts": true, ".tsx": true, ".mjs": true, ".cjs": true,
	".mts": true, ".cts": true, ".vue": true, ".svelte": true,
}

// C/C++ 测试文件扩展名（test_ 前缀 / _test 后缀配套约束）。
var cLikeTestExts = map[string]bool{
	".c": true, ".cc": true, ".cpp": true, ".cxx": true, ".h": true, ".hpp": true,
}

// 驼峰类测试后缀的语言扩展名（UserServiceTest.java / OrderServiceTest.kt 等）。
var classTestExts = map[string]bool{
	".java": true, ".kt": true, ".kts": true, ".scala": true, ".groovy": true,
	".cs": true, ".vb": true, ".fs": true, ".swift": true, ".m": true, ".mm": true,
	".hs": true, ".php": true,
}

// 驼峰类测试名后缀（大小写敏感，避免 Latest.java 这类误判）。
var classTestSuffixes = []string{
	"TestCase", "TestFixture", "TestSuite", "Tester", "Tests", "Test",
	"ITCase", "ITest", "IT", "Specs", "Spec", "Suite",
}

// 小写测试装饰后缀（按目录约定之外的命名规则识别）。
var lowerTestSuffixes = []string{
	"_test.go",
	"_test.py", "_tests.py",
	"_test.rb", "_spec.rb",
	"_test.rs", "_tests.rs",
	"_test.exs", "_test.ex",
	"_test.dart",
	"_test.lua", "_spec.lua",
	"_test.yaml", "_test.yml", ".test.yaml", ".test.yml",
	"_test.sh", "_test.bash", ".test.sh", ".test.bash",
	"_test.c", "_test.cc", "_test.cpp", "_test.cxx", "_test.h", "_test.hpp",
	"_test.clj", "_test.cljs", "_test.cljc",
	"_suite.erl", ".t.sol",
	".bats", ".feature", ".robot",
}

// normalizeRepoPath 统一路径分隔并清理 ./ 与冗余段；空/当前目录返回空串。
func normalizeRepoPath(p string) string {
	p = strings.TrimSpace(strings.ReplaceAll(p, "\\", "/"))
	if p == "" {
		return ""
	}
	p = path.Clean(p)
	p = strings.TrimPrefix(p, "./")
	if p == "." {
		return ""
	}
	return p
}

// isTestPath 多语言测试文件识别（issue #220）：测试目录段 + 语言命名模式表。
func isTestPath(p string) bool {
	clean := normalizeRepoPath(p)
	if clean == "" {
		return false
	}
	lower := strings.ToLower(clean)
	segs := strings.Split(lower, "/")
	for _, seg := range segs[:len(segs)-1] {
		if testDirSegments[seg] {
			return true
		}
	}
	// 保留原始大小写给驼峰类后缀判定（UserServiceTest.java vs Latest.java）。
	return isTestBaseName(path.Base(clean))
}

// isTestBaseName 按语言/栈模式识别测试文件名（不含目录约定）。
func isTestBaseName(base string) bool {
	lower := strings.ToLower(base)
	switch lower {
	case "conftest.py", "test.py", "tests.py":
		return true
	}
	// JS/TS：*.test.* / *.spec.* / Cypress *.cy.*（限前端扩展名）。
	if strings.Contains(lower, ".test.") || strings.Contains(lower, ".spec.") || strings.Contains(lower, ".cy.") {
		if jsTestExts[path.Ext(lower)] {
			return true
		}
	}
	for _, suf := range lowerTestSuffixes {
		if strings.HasSuffix(lower, suf) {
			return true
		}
	}
	stem, ext := splitBaseExt(base)
	lowExt := strings.ToLower(ext)
	if strings.HasPrefix(lower, "test_") {
		switch {
		case lowExt == ".py" || lowExt == ".rb" || lowExt == ".rs" ||
			lowExt == ".lua" || lowExt == ".sh" || lowExt == ".bash" ||
			cLikeTestExts[lowExt]:
			return true
		}
	}
	if strings.HasPrefix(lower, "test-") && (lowExt == ".r" || lowExt == ".sh" || lowExt == ".bash") {
		return true
	}
	if cLikeTestExts[lowExt] && (hasClassTestSuffix(stem) || hasClassTestPrefix(stem)) {
		return true
	}
	if classTestExts[lowExt] && (hasClassTestSuffix(stem) || hasClassTestPrefix(stem)) {
		return true
	}
	return false
}

func splitBaseExt(base string) (stem, ext string) {
	ext = path.Ext(base)
	stem = strings.TrimSuffix(base, ext)
	return stem, ext
}

func hasClassTestSuffix(stem string) bool {
	for _, suf := range classTestSuffixes {
		if strings.HasSuffix(stem, suf) {
			return true
		}
	}
	return false
}

// hasClassTestPrefix JUnit 3 风格 TestFoo（Test 后接大写字母，避免 Testable）。
func hasClassTestPrefix(stem string) bool {
	if !strings.HasPrefix(stem, "Test") || len(stem) <= len("Test") {
		return false
	}
	rest := []rune(stem[len("Test"):])
	return len(rest) > 0 && unicode.IsUpper(rest[0])
}

// testStem 从测试文件路径提取可配对 stem（剥语言测试装饰/扩展名）；
// 支撑/夹具文件返回空串（仍计入测试面，但不猜归属）。
func testStem(p string) string {
	clean := normalizeRepoPath(p)
	if clean == "" {
		return ""
	}
	segs := strings.Split(strings.ToLower(clean), "/")
	for _, seg := range segs[:len(segs)-1] {
		if testSupportSegments[seg] {
			return ""
		}
	}
	base := path.Base(clean)
	if base == "" {
		return ""
	}
	lower := strings.ToLower(base)
	switch lower {
	case "conftest.py", "test.py", "tests.py", "__init__.py":
		return ""
	}
	stem, ext := splitBaseExt(base)
	lowExt := strings.ToLower(ext)
	switch {
	case jsTestExts[lowExt] && earliestDecoIndex(lower, ".test.", ".spec.") > 0:
		stem = base[:earliestDecoIndex(lower, ".test.", ".spec.")]
	case jsTestExts[lowExt] && strings.Contains(lower, ".cy."):
		stem = trimSuffixFold(stem, ".cy")
	case (classTestExts[lowExt] || cLikeTestExts[lowExt]) && hasClassTestSuffix(stem):
		stem = stripClassSuffix(stem)
	case classTestExts[lowExt] && hasClassTestPrefix(stem):
		stem = stem[len("Test"):]
	default:
		stem = stripLangDecoration(stem, lowExt)
	}
	if stem == "" || strings.HasPrefix(stem, "_") || strings.HasPrefix(stem, ".") {
		return ""
	}
	if testStemDenylist[strings.ToLower(stem)] || !hasAlnum(stem) {
		return ""
	}
	return stem
}

func earliestDecoIndex(lower string, decos ...string) int {
	best := -1
	for _, d := range decos {
		if i := strings.Index(lower, d); i >= 0 && (best < 0 || i < best) {
			best = i
		}
	}
	return best
}

func stripClassSuffix(stem string) string {
	for _, suf := range classTestSuffixes {
		if strings.HasSuffix(stem, suf) {
			return strings.TrimSuffix(stem, suf)
		}
	}
	return stem
}

// stripLangDecoration 按扩展名剥除对应语言的测试前缀/后缀（大小写不敏感）。
func stripLangDecoration(stem, lowExt string) string {
	trimPrefix := func(prefix string) (string, bool) { return trimPrefixFold(stem, prefix) }
	trimSuffix := func(suffix string) string {
		if out := trimSuffixFold(stem, suffix); out != stem {
			return out
		}
		return stem
	}
	if cLikeTestExts[lowExt] {
		if s, ok := trimPrefix("test_"); ok {
			return s
		}
		if s := trimSuffix("_test"); s != stem {
			return s
		}
		return trimSuffix("_tests")
	}
	switch lowExt {
	case ".go":
		return trimSuffix("_test")
	case ".py":
		if s, ok := trimPrefix("test_"); ok {
			return s
		}
		if s := trimSuffix("_tests"); s != stem {
			return s
		}
		return trimSuffix("_test")
	case ".rb":
		if s, ok := trimPrefix("test_"); ok {
			return s
		}
		if s := trimSuffix("_spec"); s != stem {
			return s
		}
		return trimSuffix("_test")
	case ".rs":
		if s, ok := trimPrefix("test_"); ok {
			return s
		}
		if s := trimSuffix("_tests"); s != stem {
			return s
		}
		return trimSuffix("_test")
	case ".exs", ".ex", ".dart":
		return trimSuffix("_test")
	case ".lua":
		if s, ok := trimPrefix("test_"); ok {
			return s
		}
		if s := trimSuffix("_spec"); s != stem {
			return s
		}
		return trimSuffix("_test")
	case ".r":
		if s, ok := trimPrefix("test-"); ok {
			return s
		}
		if s, ok := trimPrefix("test_"); ok {
			return s
		}
		return stem
	case ".erl":
		return trimSuffix("_suite")
	case ".bats":
		if s, ok := trimPrefix("test_"); ok {
			return s
		}
		if s, ok := trimPrefix("test-"); ok {
			return s
		}
		return stem
	case ".sh", ".bash":
		if s, ok := trimPrefix("test_"); ok {
			return s
		}
		if s := trimSuffix("_test"); s != stem {
			return s
		}
		return trimSuffix(".test")
	case ".yaml", ".yml":
		if s := trimSuffix("_test"); s != stem {
			return s
		}
		return trimSuffix(".test")
	case ".clj", ".cljs", ".cljc":
		return trimSuffix("_test")
	case ".sol":
		return trimSuffix(".t")
	}
	return stem
}

func trimPrefixFold(s, prefix string) (string, bool) {
	if len(s) < len(prefix) || !strings.EqualFold(s[:len(prefix)], prefix) {
		return s, false
	}
	return s[len(prefix):], true
}

func trimSuffixFold(s, suffix string) string {
	if len(s) >= len(suffix) && strings.EqualFold(s[len(s)-len(suffix):], suffix) {
		return s[:len(s)-len(suffix)]
	}
	return s
}

func hasAlnum(s string) bool {
	return strings.ContainsFunc(s, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) })
}
