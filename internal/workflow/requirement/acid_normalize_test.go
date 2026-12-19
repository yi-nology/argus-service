package requirement

import (
	"testing"

	"github.com/yi-nology/argus/internal/plugin"
)

// TestAlignChecksToSpec_IDVariants R3 模型偶发把 AC-1 写成 ac-1/AC1/1 或带空白，
// 旧实现直接当"发明条目"丢弃，随后又被补齐为 unverifiable → 误触 R5.3。
// 归一化后按 spec 正式 ID 对齐；真正编造的 AC-9 仍必须丢弃。
func TestAlignChecksToSpec_IDVariants(t *testing.T) {
	spec := &plugin.RequirementSpec{ACs: []plugin.AcceptanceCriterion{
		{ID: "AC-1", Text: "a"}, {ID: "AC-2", Text: "b"},
	}}
	rep := &plugin.ComplianceReport{Checks: []plugin.ACCheck{
		{ID: "ac-1", Status: plugin.ACImplemented},
		{ID: " AC2 ", Status: plugin.ACPartial},
		{ID: "AC-9", Status: plugin.ACImplemented},
	}}
	dropped, fixed := alignChecksToSpec(spec, rep)
	if dropped != 1 || fixed != 0 {
		t.Fatalf("dropped=%d fixed=%d want 1/0; checks=%+v", dropped, fixed, rep.Checks)
	}
	if len(rep.Checks) != 2 {
		t.Fatalf("应保留 2 条对齐后 check: %+v", rep.Checks)
	}
	if rep.Checks[0].ID != "AC-1" || rep.Checks[1].ID != "AC-2" {
		t.Fatalf("ID 未归一为 spec 正式值: %+v", rep.Checks)
	}
	if rep.Checks[0].Status != plugin.ACImplemented || rep.Checks[1].Status != plugin.ACPartial {
		t.Fatalf("状态被破坏: %+v", rep.Checks)
	}
}

// 归一后同 ID 重复仍按保守状态合并。
func TestAlignChecksToSpec_IDVariantDuplicate(t *testing.T) {
	spec := &plugin.RequirementSpec{ACs: []plugin.AcceptanceCriterion{{ID: "AC-1", Text: "a"}}}
	rep := &plugin.ComplianceReport{Checks: []plugin.ACCheck{
		{ID: "ac-1", Status: plugin.ACImplemented},
		{ID: "AC1", Status: plugin.ACUnverifiable},
		{ID: "1", Status: plugin.ACImplemented},
	}}
	_, fixed := alignChecksToSpec(spec, rep)
	if fixed != 0 || len(rep.Checks) != 1 {
		t.Fatalf("重复 ID 应合并为 1 条: fixed=%d checks=%+v", fixed, rep.Checks)
	}
	if rep.Checks[0].ID != "AC-1" || rep.Checks[0].Status != plugin.ACUnverifiable {
		t.Fatalf("应保留更保守状态: %+v", rep.Checks[0])
	}
}
