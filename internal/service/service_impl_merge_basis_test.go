package service

import (
	"strings"
	"testing"

	"github.com/yi-nology/argus/internal/storage"
)

func TestClassifyDisposition(t *testing.T) {
	cases := []struct {
		name string
		p    storage.FindingPrint
		want string
	}{
		{"suppressed wins", storage.FindingPrint{Status: storage.PrintSuppressed, Resolution: "ignored"}, "suppressed"},
		{"ignored", storage.FindingPrint{Status: storage.PrintOpen, Resolution: "ignored"}, "ignored"},
		{"addressed", storage.FindingPrint{Status: storage.PrintOpen, Resolution: "addressed"}, "addressed"},
		{"stale", storage.FindingPrint{Status: storage.PrintOpen, Staleness: "stale"}, "stale"},
		{"pending", storage.FindingPrint{Status: storage.PrintOpen}, "pending"},
	}
	for _, c := range cases {
		if got := classifyDisposition(c.p); got != c.want {
			t.Errorf("%s: got %q want %q", c.name, got, c.want)
		}
	}
}

func TestBasisAdvice(t *testing.T) {
	mk := func(blocking, stale, suppressed, open int) *MergeDecisionBasis {
		return &MergeDecisionBasis{Counts: mergeBasisCounts{
			BlockingOpen: blocking, Stale: stale, Suppressed: suppressed, Open: open,
		}}
	}
	if got := basisAdvice(mk(2, 0, 0, 2)); !strings.Contains(got, "critical") {
		t.Errorf("blocking advice = %q", got)
	}
	if got := basisAdvice(mk(0, 1, 0, 1)); !strings.Contains(got, "未复现") {
		t.Errorf("stale advice = %q", got)
	}
	if got := basisAdvice(mk(0, 0, 3, 0)); !strings.Contains(got, "误报") {
		t.Errorf("suppressed advice = %q", got)
	}
	if got := basisAdvice(mk(0, 0, 0, 0)); !strings.Contains(got, "无未处理") {
		t.Errorf("clean advice = %q", got)
	}
}

func TestDispositionRankOrdersBlockingFirst(t *testing.T) {
	pendingHigh := mergeBasisFinding{HumanDisposition: "pending", Severity: "high"}
	pendingLow := mergeBasisFinding{HumanDisposition: "pending", Severity: "low"}
	suppressed := mergeBasisFinding{HumanDisposition: "suppressed"}
	if dispositionRank(pendingHigh) >= dispositionRank(pendingLow) {
		t.Error("high pending must rank before low pending")
	}
	if dispositionRank(pendingLow) >= dispositionRank(suppressed) {
		t.Error("pending must rank before suppressed")
	}
}

func TestSeverityRank(t *testing.T) {
	if severityRank("CRITICAL") != 0 || severityRank("high") != 1 || severityRank("low") != 3 || severityRank("") != 4 {
		t.Fatal("severityRank vocabulary drift")
	}
}

func TestDirUsage(t *testing.T) {
	dir := t.TempDir()
	if b, f, note := dirUsage(dir); b != 0 || f != 0 || note != "" {
		t.Fatalf("empty dir: %d %d %q", b, f, note)
	}
	if b, _, note := dirUsage("/no/such/path"); b != 0 || !strings.Contains(note, "unreadable") {
		t.Fatalf("missing dir: %d %q", b, note)
	}
	if b, _, note := dirUsage(""); b != 0 || note != "unconfigured" {
		t.Fatalf("unconfigured: %d %q", b, note)
	}
}
