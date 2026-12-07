package dispatch

import (
	"testing"

	"github.com/yi-nology/argus/internal/domain"
	"github.com/yi-nology/argus/internal/plugin"
)

// V12-b：同一问题被 advisory/blocking 同时报告时取 blocking（Advisory=false）。
func TestMergeAdvisoryBlockingWins(t *testing.T) {
	a := &mergeAcc{
		finding: domain.Finding{File: "a.go", Line: 1, Severity: plugin.SeverityLow, Comment: "x", Advisory: true},
		bys:     map[string]bool{"bot:a": true}, byOrder: []string{"bot:a"},
	}
	a.mergeInto(domain.Finding{File: "a.go", Line: 1, Severity: plugin.SeverityHigh, Comment: "x", By: "bot:b"})
	if a.finding.Advisory {
		t.Fatal("blocking report should clear advisory")
	}
	if a.finding.Severity != plugin.SeverityHigh {
		t.Fatalf("severity=%s", a.finding.Severity)
	}

	b := &mergeAcc{
		finding: domain.Finding{File: "a.go", Line: 1, Severity: plugin.SeverityLow, Comment: "x", Advisory: true},
		bys:     map[string]bool{"bot:a": true}, byOrder: []string{"bot:a"},
	}
	b.mergeInto(domain.Finding{File: "a.go", Line: 1, Severity: plugin.SeverityMedium, Comment: "x", Advisory: true, By: "bot:b"})
	if !b.finding.Advisory {
		t.Fatal("advisory+advisory should stay advisory")
	}
}
