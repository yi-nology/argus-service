package requirement

import (
	"testing"

	"github.com/yi-nology/argus/internal/plugin"
)

func TestValidEvidence_RejectsZeroAndInvertedLineRange(t *testing.T) {
	for _, ev := range []string{"main.go:0", "main.go:0-5", "main.go:12-5"} {
		if ValidEvidence(ev) {
			t.Fatalf("非法行号/倒置范围不应通过格式校验: %q", ev)
		}
	}
	for _, ev := range []string{"main.go:1", "main.go:12-12", "main.go:12-15"} {
		if !ValidEvidence(ev) {
			t.Fatalf("合法行号/范围应通过格式校验: %q", ev)
		}
	}
}

func TestEnforceEvidenceScoped_RejectsParentTraversal(t *testing.T) {
	changed := map[string]bool{"main.go": true}
	rep := &plugin.ComplianceReport{Checks: []plugin.ACCheck{
		{ID: "AC-1", Status: plugin.ACImplemented, Evidence: "../main.go:1"},
	}}
	if n := EnforceEvidenceScoped(rep, changed); n != 1 || rep.Checks[0].Status != plugin.ACUnverifiable {
		t.Fatalf("父目录穿越证据必须降级: n=%d status=%s", n, rep.Checks[0].Status)
	}
}

func TestDetailIndicatesExisting_CommonPhrases(t *testing.T) {
	for _, s := range []string{"口径已一致", "口径一致，无需改动", "与上游已对齐", "行为一致"} {
		if !detailIndicatesExisting(s) {
			t.Fatalf("既有语义说明应被识别: %q", s)
		}
	}
	if detailIndicatesExisting("完全未实现") {
		t.Fatal("未实现描述不应被误判为既有实现")
	}
}

func TestEnforceEvidenceScopedWithReader_LineRangeBounds(t *testing.T) {
	changed := map[string]bool{"docs/x.md": true}
	reader := fakeEvidenceReader{files: map[string][]string{
		"internal/db/contracts.go": {"package db", "", "func Contract() {}"},
	}}
	mk := func(ev string) *plugin.ComplianceReport {
		return &plugin.ComplianceReport{Checks: []plugin.ACCheck{
			{ID: "AC-1", Status: plugin.ACImplemented, Evidence: ev, Detail: "既有实现，无需改动"},
		}}
	}
	if rep := mk("internal/db/contracts.go:2-3"); EnforceEvidenceScopedWithReader(rep, changed, reader) != 0 ||
		rep.Checks[0].Status != plugin.ACImplemented {
		t.Fatalf("范围内存在有效非空行应放行: %+v", rep.Checks[0])
	}
	if rep := mk("internal/db/contracts.go:3-9"); EnforceEvidenceScopedWithReader(rep, changed, reader) != 1 ||
		rep.Checks[0].Status != plugin.ACUnverifiable {
		t.Fatalf("范围终点越界应降级: %+v", rep.Checks[0])
	}
}
