package plugin

import (
	"strings"
	"testing"
)

// #210/#211/#212 综合段扩展字段：钳制（条数/单条 runes）、零值兼容与空判。
func TestSanitizeAnalystExtendedClamps(t *testing.T) {
	many := make([]string, analystMaxItems+5)
	for i := range many {
		many[i] = "条目"
	}
	long := strings.Repeat("长", analystMaxItemRunes+30)
	w := &FindingsWire{
		Summary:    &ChangeSummary{Features: many, Fixes: []string{long}},
		Impact:     &ImpactMatrix{Callers: long, Tests: "有覆盖"},
		RiskGrades: []RiskGrade{{Level: "高", Note: long}, {Level: " ", Note: " "}},
		Checked:    &CheckedSection{Callers: "已核调用方"},
		Design:     &Design{Triggered: true, Blocking: true, FirstMove: "先修 R1", KeepAsIs: true},
	}
	sec := SanitizeAnalyst(w)
	if sec.IsEmpty() {
		t.Fatal("有内容不应判空")
	}
	if len(sec.Summary.Features) != analystMaxItems {
		t.Fatalf("列表条数未钳制: %d", len(sec.Summary.Features))
	}
	if !strings.HasSuffix(sec.Summary.Features[len(sec.Summary.Features)-1], "…（截断）") {
		t.Fatalf("条数截断未留痕: %q", sec.Summary.Features[len(sec.Summary.Features)-1])
	}
	if n := len([]rune(sec.Summary.Fixes[0])); n > analystMaxItemRunes+1 {
		t.Fatalf("单条未钳制: %d runes", n)
	}
	if !strings.HasSuffix(sec.Summary.Fixes[0], "…") {
		t.Fatalf("单条截断未留痕: %q", sec.Summary.Fixes[0])
	}
	if !strings.HasSuffix(sec.Impact.Callers, "…") {
		t.Fatalf("影响面单维未钳制: %q", sec.Impact.Callers)
	}
	if sec.Impact.Tests != "有覆盖" {
		t.Fatalf("未超限维被改: %q", sec.Impact.Tests)
	}
	if len(sec.RiskGrades) != 1 || sec.RiskGrades[0].Level != "高" {
		t.Fatalf("空风险分级条目应丢弃: %+v", sec.RiskGrades)
	}
	if sec.Checked == nil || sec.Checked.Callers != "已核调用方" {
		t.Fatalf("已核段丢失: %+v", sec.Checked)
	}
	if sec.Design == nil || !sec.Design.Blocking || sec.Design.FirstMove != "先修 R1" || !sec.Design.KeepAsIs {
		t.Fatalf("design 结构化字段丢失: %+v", sec.Design)
	}
}

func TestSanitizeAnalystLegacyZeroCompatible(t *testing.T) {
	// 旧输出无新字段：零值兼容，新字段全为 nil。
	legacy := &FindingsWire{
		Claims: []Claim{{Claim: "c", Evidence: "a.go:1", Status: ClaimImplemented}},
		Design: &Design{Triggered: false},
	}
	sec := SanitizeAnalyst(legacy)
	if sec.IsEmpty() {
		t.Fatal("旧输出有 claims 不应判空")
	}
	if sec.Summary != nil || sec.Impact != nil || sec.RiskGrades != nil || sec.Checked != nil {
		t.Fatalf("旧输出零值字段应保持 nil: %+v", sec)
	}
	// 全空（旧降级形态）仍判空，退化逻辑不变。
	empty := SanitizeAnalyst(&FindingsWire{Design: &Design{Triggered: false}})
	if !empty.IsEmpty() {
		t.Fatal("全空产出应判空")
	}
	// 仅结构化 design 裁决字段非空也算有内容（不误判降级）。
	blocked := SanitizeAnalyst(&FindingsWire{Design: &Design{Triggered: true, Blocking: true}})
	if blocked.IsEmpty() {
		t.Fatal("blocking=true 应判非空")
	}
	// 仅 summary/impact/risk_grades/checked 任一非空也判非空。
	secSummary := SanitizeAnalyst(&FindingsWire{Summary: &ChangeSummary{Features: []string{"功能 x"}}})
	if secSummary.IsEmpty() {
		t.Fatal("summary 非空应判非空")
	}
	secImpact := SanitizeAnalyst(&FindingsWire{Impact: &ImpactMatrix{Data: "无变化"}})
	if secImpact.IsEmpty() {
		t.Fatal("impact 非空应判非空")
	}
	secGrades := SanitizeAnalyst(&FindingsWire{RiskGrades: []RiskGrade{{Level: "低", Note: "无"}}})
	if secGrades.IsEmpty() {
		t.Fatal("risk_grades 非空应判非空")
	}
	secChecked := SanitizeAnalyst(&FindingsWire{Checked: &CheckedSection{Compat: "兼容"}})
	if secChecked.IsEmpty() {
		t.Fatal("checked 非空应判非空")
	}
}

func TestAnalystExtEmptyPredicates(t *testing.T) {
	if !(&ChangeSummary{}).Empty() || (&ChangeSummary{Tests: []string{"t"}}).Empty() {
		t.Fatal("ChangeSummary.Empty 判据错")
	}
	if !(&ImpactMatrix{}).Empty() || (&ImpactMatrix{Runtime: "ok"}).Empty() {
		t.Fatal("ImpactMatrix.Empty 判据错")
	}
	if !(&CheckedSection{}).Empty() || (&CheckedSection{Discussions: "x"}).Empty() {
		t.Fatal("CheckedSection.Empty 判据错")
	}
	if !(*Design)(nil).IsEmpty() || !(&Design{Triggered: false}).IsEmpty() {
		t.Fatal("Design.IsEmpty 应判空")
	}
	if (&Design{KeepAsIs: true}).IsEmpty() {
		t.Fatal("KeepAsIs=true 应判非空")
	}
}
