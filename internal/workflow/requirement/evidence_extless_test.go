package requirement

import (
	"testing"

	"github.com/yi-nology/argus/internal/plugin"
)

// TestEnforceEvidenceScoped_ExtensionlessFiles VERSION/NOTICE 等无扩展名工程文件
// 也是合法证据路径（线上 vendor/shellkit/VERSION:1 被误判证据不合法降级 AC-1）。
func TestEnforceEvidenceScoped_ExtensionlessFiles(t *testing.T) {
	cases := []struct {
		ev, path string
	}{
		{"vendor/shellkit/VERSION:1", "vendor/shellkit/VERSION"},
		{"NOTICE:12-14", "NOTICE"},
		{"docs/OWNERS:3", "docs/OWNERS"},
	}
	for _, tc := range cases {
		if !ValidEvidence(tc.ev) {
			t.Fatalf("ValidEvidence(%q) 应为 true", tc.ev)
		}
		changed := map[string]bool{tc.path: true}
		rep := &plugin.ComplianceReport{Checks: []plugin.ACCheck{
			{ID: "AC-1", Status: plugin.ACImplemented, Evidence: tc.ev},
		}}
		if n := EnforceEvidenceScoped(rep, changed); n != 0 || rep.Checks[0].Status != plugin.ACImplemented {
			t.Fatalf("无扩展名证据 %q 不应降级: n=%d status=%s", tc.ev, n, rep.Checks[0].Status)
		}
	}
}
