package reportview

import (
	"strings"
	"testing"

	"github.com/yi-nology/argus/internal/domain"
)

func TestEvidenceLineLevelSuffix(t *testing.T) {
	f := domain.Finding{
		File: "a.go", Line: 3, Severity: "high", Comment: "问题",
		Evidence: "a.go:3 拼接点未参数化", EvidenceStatus: domain.EvidenceVerified,
	}
	line := evidenceLine(f, "  ")
	if !strings.Contains(line, "📎 证据：a.go:3 拼接点未参数化") {
		t.Fatalf("evidence line=%q", line)
	}
	if !strings.Contains(line, "（E3 内容对账通过）") {
		t.Fatalf("missing level suffix: %q", line)
	}
	if got := evidenceLine(domain.Finding{}, ""); got != "" {
		t.Fatalf("empty evidence should render nothing, got %q", got)
	}
}
