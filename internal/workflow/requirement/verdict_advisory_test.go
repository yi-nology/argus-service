package requirement

import (
	"testing"

	"github.com/yi-nology/argus/internal/domain"
)

// V12-b：advisory findings 不进入 R5 否决面（只进报告）。
func TestVerdictScopedAdvisoryIgnored(t *testing.T) {
	highAdvisory := []domain.Finding{{
		File: "a.go", Line: 1, Severity: "high", Comment: "风险", Advisory: true,
	}}
	v, rule, _ := VerdictScoped(nil, nil, highAdvisory, nil)
	if v != VerdictApprove || rule != "R5.5" {
		t.Fatalf("advisory high should not veto: %s/%s", v, rule)
	}

	blocking := []domain.Finding{{
		File: "a.go", Line: 1, Severity: "high", Comment: "风险",
	}}
	v, rule, _ = VerdictScoped(nil, nil, blocking, nil)
	if v != VerdictRequestChanges || rule != "R5.2" {
		t.Fatalf("blocking high should veto: %s/%s", v, rule)
	}

	// 混绑：advisory high 不影响 blocking medium 的 R5.4 档
	mixed := []domain.Finding{
		{File: "a.go", Line: 1, Severity: "high", Comment: "建议", Advisory: true},
		{File: "b.go", Line: 2, Severity: "medium", Comment: "阻断"},
	}
	v, rule, _ = VerdictScoped(nil, nil, mixed, nil)
	if v != VerdictComment || rule != "R5.4" {
		t.Fatalf("mixed verdict: %s/%s", v, rule)
	}
}
