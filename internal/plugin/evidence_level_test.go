package plugin

import (
	"testing"

	"github.com/yi-nology/argus/internal/domain"
)

func TestEvidenceLevel(t *testing.T) {
	cases := []struct {
		name  string
		f     domain.Finding
		level string
		label string
	}{
		{"no evidence", domain.Finding{}, "E0", "无有效引用"},
		{"text evidence unverified", domain.Finding{Evidence: "a.go:1"}, "E1", "引用未证实"},
		{"invalid", domain.Finding{EvidenceStatus: domain.EvidenceInvalid}, "E0", "无有效引用"},
		{"unverified", domain.Finding{EvidenceStatus: domain.EvidenceUnverified}, "E1", "引用未证实"},
		{"structural", domain.Finding{EvidenceStatus: domain.EvidenceStructuralValid}, "E2", "结构一致"},
		{"verified", domain.Finding{EvidenceStatus: domain.EvidenceVerified}, "E3", "内容对账通过"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := EvidenceLevel(tc.f); got != tc.level {
				t.Fatalf("level=%q want %q", got, tc.level)
			}
			if got := EvidenceLevelLabel(tc.level); got != tc.label {
				t.Fatalf("label=%q want %q", got, tc.label)
			}
		})
	}
	if EvidenceLevelLabel("E9") != "" {
		t.Fatal("unknown level should have empty label")
	}
}
