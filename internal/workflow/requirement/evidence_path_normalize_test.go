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

// TestEnforceEvidenceScoped_CustomExtensionsAndLineLists 证据格式兼容真实输出：
// 复合扩展名（dockerfile.aarch64）、无扩展名工程文件（Makefile）、斜杠行号列表
// （a.go:12/34）与多行号逗号列表都应通过格式校验且路径范围仍严格核对。
func TestEnforceEvidenceScoped_CustomExtensionsAndLineLists(t *testing.T) {
	changed := map[string]bool{
		"grafana/kylin-insights-grafana/v10sp1/dockerfile.aarch64": true,
		"deploy/Makefile":            true,
		"pkg/a.go":                   true,
		"scripts/publish-release.sh": true,
	}
	cases := []string{
		"grafana/kylin-insights-grafana/v10sp1/dockerfile.aarch64:60",
		"deploy/Makefile:12",
		"pkg/a.go:12/34",
		"scripts/publish-release.sh:96,102-104",
		"`pkg/a.go:12/34`, deploy/Makefile:12",
	}
	for _, ev := range cases {
		rep := &plugin.ComplianceReport{Checks: []plugin.ACCheck{
			{ID: "AC-1", Status: plugin.ACImplemented, Evidence: ev},
		}}
		if n := EnforceEvidenceScoped(rep, changed); n != 0 || rep.Checks[0].Status != plugin.ACImplemented {
			t.Fatalf("证据 %q 不应被误降级: n=%d status=%s", ev, n, rep.Checks[0].Status)
		}
	}
	// 格式放宽不削弱范围校验：路径不在变更集内仍降级。
	rep := &plugin.ComplianceReport{Checks: []plugin.ACCheck{
		{ID: "AC-1", Status: plugin.ACImplemented, Evidence: "grafana/other/Dockerfile:60"},
	}}
	if n := EnforceEvidenceScoped(rep, changed); n != 1 || rep.Checks[0].Status != plugin.ACUnverifiable {
		t.Fatalf("范围外路径仍应降级: n=%d status=%s", n, rep.Checks[0].Status)
	}
	// 非行号形态仍不合法（防跨片段绕过回归）。
	for _, ev := range []string{"pkg/a.go:not-a-line", "deploy/Makefile:abc"} {
		if ValidEvidence(ev) {
			t.Fatalf("非法行号不应通过格式校验: %q", ev)
		}
	}
}

// TestEnforceEvidenceScoped_RepoPrefixPath 模型偶尔给证据路径加仓库/顶层目录前缀
// （kylin-delivery-copilot/internal/x.go），按 "/" 边界后缀命中变更文件集应放行。
func TestEnforceEvidenceScoped_RepoPrefixPath(t *testing.T) {
	changed := map[string]bool{"internal/db/contracts.go": true}
	rep := &plugin.ComplianceReport{Checks: []plugin.ACCheck{
		{ID: "AC-1", Status: plugin.ACImplemented, Evidence: "kylin-delivery-copilot/internal/db/contracts.go:47"},
	}}
	if n := EnforceEvidenceScoped(rep, changed); n != 0 || rep.Checks[0].Status != plugin.ACImplemented {
		t.Fatalf("仓库前缀路径不应降级: n=%d status=%s", n, rep.Checks[0].Status)
	}
	// 非变更文件的相似后缀不得误放行。
	rep2 := &plugin.ComplianceReport{Checks: []plugin.ACCheck{
		{ID: "AC-1", Status: plugin.ACImplemented, Evidence: "kylin-delivery-copilot/internal/other.go:1"},
	}}
	if n := EnforceEvidenceScoped(rep2, changed); n != 1 {
		t.Fatalf("其他文件仍应降级: n=%d", n)
	}
}
