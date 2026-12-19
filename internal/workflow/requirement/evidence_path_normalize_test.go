package requirement

import (
	"testing"

	"github.com/yi-nology/argus/internal/plugin"
)

// TestEnforceEvidenceScoped_PathDecorations 证据路径带反引号/引号或 ./ 前缀时，
// 旧实现把装饰符当成路径一部分导致范围校验失败 → 误降级 unverifiable。
func TestEnforceEvidenceScoped_PathDecorations(t *testing.T) {
	changed := map[string]bool{"config/config.go": true, "pkg/a.go": true}
	cases := []string{
		"`config/config.go:72`",
		"./config/config.go:72",
		`"pkg/a.go:12"`,
		"`./pkg/a.go:12`",
	}
	for _, ev := range cases {
		rep := &plugin.ComplianceReport{Checks: []plugin.ACCheck{
			{ID: "AC-1", Status: plugin.ACImplemented, Evidence: ev},
		}}
		if n := EnforceEvidenceScoped(rep, changed); n != 0 || rep.Checks[0].Status != plugin.ACImplemented {
			t.Fatalf("证据 %q 不应被降级: n=%d status=%s", ev, n, rep.Checks[0].Status)
		}
	}
	// 真正伪造路径仍必须降级。
	rep := &plugin.ComplianceReport{Checks: []plugin.ACCheck{
		{ID: "AC-1", Status: plugin.ACImplemented, Evidence: "`fake/config.go:72`"},
	}}
	if n := EnforceEvidenceScoped(rep, changed); n != 1 || rep.Checks[0].Status != plugin.ACUnverifiable {
		t.Fatalf("伪造路径仍应降级: n=%d status=%s", n, rep.Checks[0].Status)
	}
}

// TestEnforceEvidenceScoped_LineAnchors 支持 GitHub 风格 #L12 / :L12 / #L12-L15 行号锚点。
func TestEnforceEvidenceScoped_LineAnchors(t *testing.T) {
	changed := map[string]bool{"config/config.go": true, "pkg/a.go": true}
	for _, ev := range []string{
		"config/config.go#L72",
		"pkg/a.go:L12",
		"`config/config.go#L72-L75`",
	} {
		rep := &plugin.ComplianceReport{Checks: []plugin.ACCheck{
			{ID: "AC-1", Status: plugin.ACImplemented, Evidence: ev},
		}}
		if n := EnforceEvidenceScoped(rep, changed); n != 0 || rep.Checks[0].Status != plugin.ACImplemented {
			t.Fatalf("锚点证据 %q 不应降级: n=%d status=%s", ev, n, rep.Checks[0].Status)
		}
	}
}
