package bootstrap

import (
	"strings"
	"testing"
)

// TestReviewerFocusSpecialists 钉内置审查插件的专业化人设分工
// （2026-12-14：schema-consistency 数据一致性专业选手加入——MR!370 实弹
// 教训，diff-only 通用插件抓不到「SQL 引用了不存在的列」类跨文件失配）。
func TestReviewerFocusSpecialists(t *testing.T) {
	sec := reviewerFocus("security", []string{"code-review"})
	if !strings.Contains(sec, "安全审查") {
		t.Fatalf("security focus 失真: %s", sec[:40])
	}
	sch := reviewerFocus("schema-consistency", []string{"code-review"})
	if !strings.Contains(sch, "schema") {
		t.Fatalf("schema-consistency focus 应专业化（含 schema 字样）: %s", sch[:60])
	}
	if strings.Contains(sch, "逻辑错误、边界条件") {
		t.Fatal("schema agent 不应落回 correctness 通用人设")
	}
	def := reviewerFocus("correctness", []string{"code-review"})
	if !strings.Contains(def, "正确性审查") {
		t.Fatalf("correctness focus 失真: %s", def[:40])
	}
	// skills 显式 security 优先于名字
	if got := reviewerFocus("schema-x", []string{"security"}); !strings.Contains(got, "安全审查") {
		t.Fatalf("skills=security 应优先: %s", got[:40])
	}
}

// TestDefaultPluginsFileIncludesSchemaConsistency 内置默认清单含 schema 专业选手。
func TestDefaultPluginsFileIncludesSchemaConsistency(t *testing.T) {
	pf := defaultPluginsFile()
	for _, a := range pf.Agents {
		if a.Name == "schema-consistency" {
			if a.Kind != "builtin" || len(a.Needs) == 0 {
				t.Fatalf("schema-consistency 声明失真: %+v", a)
			}
			return
		}
	}
	t.Fatal("defaultPluginsFile 缺 schema-consistency")
}
