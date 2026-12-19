package reportview

import (
	"strings"
	"testing"

	"github.com/yi-nology/argus/internal/domain"
	"github.com/yi-nology/argus/internal/plugin"
	"github.com/yi-nology/argus/internal/reporttmpl"
)

// 降级原因（Detail）必须随证据一起展示：用户看到 unverifiable 时能知道为什么。
func TestRenderComplianceShowsDowngradeNote(t *testing.T) {
	rep := Report{
		TaskID: "t-note", HeadSHA: "sha", Version: "v",
		ShowCompliance: true,
		ACs: []ACCheckView{{
			ID: "AC-1", Text: "支持哨兵模式", Status: plugin.ACUnverifiable,
			Evid: "svc/redis/redis.go:45; svc/redis/redis.go:45",
			Note: "原判 implemented 但证据缺失/不合法，已按防线 #2 降级",
		}},
		VerdictText: "⚠️ 需人工确认", Rule: "R5.3",
	}
	out := Render(rep)
	if !strings.Contains(out, "原判 implemented 但证据缺失/不合法") {
		t.Fatalf("报告应展示 AC 降级原因:\n%s", out)
	}
	if !strings.Contains(out, "svc/redis/redis.go:45; svc/redis/redis.go:45") {
		t.Fatalf("报告应保留原始证据: %s", out)
	}
}

// minimal R5.3 必须给出可执行原因（待确认 AC / scope creep / 隐藏发现计数），
// 不能只剩“⚠️ 需人工确认”。
func TestRenderMinimalR53ReasonSummary(t *testing.T) {
	r := Report{
		TaskID: "t-min-r53", HeadSHA: "sha", Version: "v",
		Template: reporttmpl.Minimal, Meta: true,
		VerdictText: "⚠️ 需人工确认", Rule: "R5.3", ShowCompliance: true,
		ACs: []ACCheckView{
			{ID: "AC-1", Text: "登录", Status: plugin.ACUnverifiable, Evid: "a.go:1"},
			{ID: "AC-2", Text: "登出", Status: plugin.ACImplemented, Evid: "a.go:2"},
		},
		ScopeCreep: []ScopeView{{File: "extra.go", Note: "需求外重构"}},
		Findings: []domain.Finding{
			{File: "a.go", Line: 1, Severity: plugin.SeverityMedium, Comment: "中危说明", By: "ocr"},
			{File: "b.go", Line: 2, Severity: plugin.SeverityLow, Comment: "低危说明", By: "ocr"},
		},
	}
	out := Render(r)
	for _, want := range []string{"### 原因摘要", "AC-1", "extra.go", "另有 2 条中/低危意见"} {
		if !strings.Contains(out, want) {
			t.Errorf("minimal R5.3 缺 %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "中危说明") || strings.Contains(out, "低危说明") {
		t.Errorf("minimal 不应展开中低危全文:\n%s", out)
	}
}

// minimal R5.1 必须指出哪些 AC 未达标。
func TestRenderMinimalR51ListsMissingACs(t *testing.T) {
	r := Report{
		TaskID: "t-min-r51", Template: reporttmpl.Minimal,
		VerdictText: "⛔ 需求未完成（2 项未达标）", Rule: "R5.1", ShowCompliance: true,
		ACs: []ACCheckView{
			{ID: "AC-2", Text: "导出 CSV", Status: plugin.ACMissing},
			{ID: "AC-5", Text: "分页", Status: plugin.ACPartial},
		},
	}
	out := Render(r)
	for _, want := range []string{"原因摘要", "AC-2（missing）", "AC-5（partial）"} {
		if !strings.Contains(out, want) {
			t.Errorf("minimal R5.1 缺 %q:\n%s", want, out)
		}
	}
}
