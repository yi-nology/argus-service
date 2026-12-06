package plugin

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/oekit/pkg/errors"

	"github.com/yi-nology/argus/internal/domain"
)

func TestParseHarnessOutputCompleted(t *testing.T) {
	out, err := ParseHarnessOutput([]byte(mustJSON(t, HarnessOutput{
		SchemaVersion: HarnessSchemaV1,
		Status:        HarnessStatusCompleted,
		Summary:       " 完成 ",
		Coverage:      &HarnessCoverage{FilesTotal: 12, FilesReviewed: 12},
		Findings: []HarnessFinding{{
			File:       " internal/foo.go ",
			Line:       42,
			Severity:   "HIGH",
			Comment:    " 越界访问 ",
			Confidence: 0.9,
		}},
		ExternalSession: " sess-1 ",
		Usage:           &HarnessUsage{Reported: true, InputTokens: 10, OutputTokens: 20, ToolCalls: 3},
	})))
	if err != nil {
		t.Fatalf("合法输出被拒：%v", err)
	}
	if out.Summary != "完成" || out.ExternalSession != "sess-1" {
		t.Fatalf("字段未归一：%+v", out)
	}
	if len(out.Findings) != 1 {
		t.Fatalf("findings 数量 %d", len(out.Findings))
	}
	f := out.Findings[0]
	if f.File != "internal/foo.go" || f.Comment != "越界访问" || f.Severity != SeverityHigh || f.Line != 42 {
		t.Fatalf("finding 未归一：%+v", f)
	}
	if out.DegradedNote() != "" {
		t.Fatalf("completed 不应有降级注记：%q", out.DegradedNote())
	}

	got := out.DomainFindings("codex")
	if len(got) != 1 {
		t.Fatalf("DomainFindings 数量 %d", len(got))
	}
	want := domain.Finding{
		File: "internal/foo.go", Line: 42, Severity: SeverityHigh,
		Comment: "越界访问", By: "codex", Confidence: 0.9,
	}
	if got[0] != want {
		t.Fatalf("DomainFindings 映射不一致：\n got=%+v\nwant=%+v", got[0], want)
	}
}

func TestParseHarnessOutputPartial(t *testing.T) {
	out, err := ParseHarnessOutput([]byte(mustJSON(t, HarnessOutput{
		SchemaVersion: HarnessSchemaV1,
		Status:        HarnessStatusPartial,
		Findings: []HarnessFinding{{
			File: "a.go", Line: 1, Severity: "medium", Comment: "部分结果",
		}},
		Missing: []string{" security 检查未执行 ", "requirement 未覆盖"},
	})))
	if err != nil {
		t.Fatalf("合法 partial 被拒：%v", err)
	}
	if len(out.Missing) != 2 || out.Missing[0] != "security 检查未执行" {
		t.Fatalf("missing 未归一：%+v", out.Missing)
	}
	note := out.DegradedNote()
	if !strings.Contains(note, DegradationMarker) || !strings.Contains(note, "security 检查未执行") {
		t.Fatalf("partial 降级注记不对：%q", note)
	}
}

func TestParseHarnessOutputPartialByCoverage(t *testing.T) {
	out, err := ParseHarnessOutput([]byte(mustJSON(t, HarnessOutput{
		SchemaVersion: HarnessSchemaV1,
		Status:        HarnessStatusPartial,
		Coverage:      &HarnessCoverage{FilesTotal: 12, FilesReviewed: 10, FilesSkipped: []string{"a.go", "b.go"}},
	})))
	if err != nil {
		t.Fatalf("覆盖缺口型 partial 被拒：%v", err)
	}
	note := out.DegradedNote()
	if !strings.Contains(note, "10/12") {
		t.Fatalf("partial 降级注记未体现覆盖缺口：%q", note)
	}
}

func TestParseHarnessOutputNonCompletedStatuses(t *testing.T) {
	for _, status := range []string{
		HarnessStatusFailed, HarnessStatusTimeout, HarnessStatusCancelled,
		HarnessStatusUnsupported, HarnessStatusUncertain,
	} {
		t.Run(status, func(t *testing.T) {
			out, err := ParseHarnessOutput([]byte(mustJSON(t, HarnessOutput{
				SchemaVersion: HarnessSchemaV1,
				Status:        status,
				Reason:        "外部执行未完成",
			})))
			if err != nil {
				t.Fatalf("合法 %s 被拒：%v", status, err)
			}
			if !strings.Contains(out.DegradedNote(), DegradationMarker) {
				t.Fatalf("%s 应有降级注记", status)
			}
		})
	}
}

func TestParseHarnessOutputRejects(t *testing.T) {
	valid := HarnessOutput{SchemaVersion: HarnessSchemaV1, Status: HarnessStatusCompleted}
	cases := []struct {
		name string
		raw  string
	}{
		{"空输出", ""},
		{"超大输入", strings.Repeat("x", maxHarnessInputBytes+1)},
		{"非法 JSON", "{"},
		{"JSON 后有多余内容", mustJSON(t, valid) + ` {"x":1}`},
		{"未知顶层字段", `{"schema_version":"argus.harness.review/v1","status":"completed","by":"evil"}`},
		{"finding 含服务端字段", `{"schema_version":"argus.harness.review/v1","status":"completed","findings":[{"file":"a.go","line":1,"severity":"high","comment":"x","fp":"evil"}]}`},
		{"schema 版本不符", mustJSON(t, HarnessOutput{SchemaVersion: "v0", Status: HarnessStatusCompleted})},
		{"未知状态", mustJSON(t, HarnessOutput{SchemaVersion: HarnessSchemaV1, Status: "done"})},
		{"completed 带 missing", mustJSON(t, HarnessOutput{SchemaVersion: HarnessSchemaV1, Status: HarnessStatusCompleted, Missing: []string{"x"}})},
		{"completed 带 reason", mustJSON(t, HarnessOutput{SchemaVersion: HarnessSchemaV1, Status: HarnessStatusCompleted, Reason: "x"})},
		{"completed 但覆盖有缺口", mustJSON(t, HarnessOutput{SchemaVersion: HarnessSchemaV1, Status: HarnessStatusCompleted, Coverage: &HarnessCoverage{FilesTotal: 12, FilesReviewed: 10}})},
		{"completed 但结果截断", mustJSON(t, HarnessOutput{SchemaVersion: HarnessSchemaV1, Status: HarnessStatusCompleted, Coverage: &HarnessCoverage{FilesTotal: 12, FilesReviewed: 12, Truncated: true}})},
		{"partial 无缺口信号", mustJSON(t, HarnessOutput{SchemaVersion: HarnessSchemaV1, Status: HarnessStatusPartial})},
		{"partial 空 missing 条目", mustJSON(t, HarnessOutput{SchemaVersion: HarnessSchemaV1, Status: HarnessStatusPartial, Missing: []string{" "}})},
		{"failed 无 reason", mustJSON(t, HarnessOutput{SchemaVersion: HarnessSchemaV1, Status: HarnessStatusFailed})},
		{"timeout 无 reason", mustJSON(t, HarnessOutput{SchemaVersion: HarnessSchemaV1, Status: HarnessStatusTimeout})},
		{"cancelled 无 reason", mustJSON(t, HarnessOutput{SchemaVersion: HarnessSchemaV1, Status: HarnessStatusCancelled})},
		{"unsupported 无 reason", mustJSON(t, HarnessOutput{SchemaVersion: HarnessSchemaV1, Status: HarnessStatusUnsupported})},
		{"uncertain 无 reason", mustJSON(t, HarnessOutput{SchemaVersion: HarnessSchemaV1, Status: HarnessStatusUncertain})},
		{"failed 带 findings", mustJSON(t, HarnessOutput{SchemaVersion: HarnessSchemaV1, Status: HarnessStatusFailed, Reason: "x", Findings: []HarnessFinding{{File: "a.go", Line: 1, Severity: "low", Comment: "x"}}})},
		{"timeout 带 findings", mustJSON(t, HarnessOutput{SchemaVersion: HarnessSchemaV1, Status: HarnessStatusTimeout, Reason: "x", Findings: []HarnessFinding{{File: "a.go", Line: 1, Severity: "low", Comment: "x"}}})},
		{"failed 带 missing", mustJSON(t, HarnessOutput{SchemaVersion: HarnessSchemaV1, Status: HarnessStatusFailed, Reason: "x", Missing: []string{"y"}})},
		{"coverage reviewed 超过 total", mustJSON(t, HarnessOutput{SchemaVersion: HarnessSchemaV1, Status: HarnessStatusPartial, Coverage: &HarnessCoverage{FilesTotal: 1, FilesReviewed: 2}, Missing: []string{"x"}})},
		{"coverage 负值", mustJSON(t, HarnessOutput{SchemaVersion: HarnessSchemaV1, Status: HarnessStatusPartial, Coverage: &HarnessCoverage{FilesTotal: -1}, Missing: []string{"x"}})},
		{"coverage skipped 非仓内路径", mustJSON(t, HarnessOutput{SchemaVersion: HarnessSchemaV1, Status: HarnessStatusPartial, Coverage: &HarnessCoverage{FilesTotal: 2, FilesReviewed: 1, FilesSkipped: []string{"../x"}}})},
		{"空 file", findingJSON(HarnessFinding{Line: 1, Severity: "low", Comment: "x"})},
		{"绝对路径", findingJSON(HarnessFinding{File: "/etc/passwd", Line: 1, Severity: "low", Comment: "x"})},
		{"路径穿越", findingJSON(HarnessFinding{File: "a/../../b", Line: 1, Severity: "low", Comment: "x"})},
		{"反斜杠路径", findingJSON(HarnessFinding{File: `a\b.go`, Line: 1, Severity: "low", Comment: "x"})},
		{"盘符路径", findingJSON(HarnessFinding{File: "C:/a.go", Line: 1, Severity: "low", Comment: "x"})},
		{"空路径段", findingJSON(HarnessFinding{File: "a//b.go", Line: 1, Severity: "low", Comment: "x"})},
		{"负行号", findingJSON(HarnessFinding{File: "a.go", Line: -1, Severity: "low", Comment: "x"})},
		{"空 comment", findingJSON(HarnessFinding{File: "a.go", Line: 1, Severity: "low"})},
		{"未知 severity", findingJSON(HarnessFinding{File: "a.go", Line: 1, Severity: "zebra", Comment: "x"})},
		{"confidence 越界", findingJSON(HarnessFinding{File: "a.go", Line: 1, Severity: "low", Comment: "x", Confidence: 1.1})},
		{"comment 超限", findingJSON(HarnessFinding{File: "a.go", Line: 1, Severity: "low", Comment: strings.Repeat("x", maxHarnessTextBytes+1)})},
		{"usage 负值", mustJSON(t, HarnessOutput{SchemaVersion: HarnessSchemaV1, Status: HarnessStatusCompleted, Usage: &HarnessUsage{Reported: true, InputTokens: -1}})},
		{"未回报却带用量", mustJSON(t, HarnessOutput{SchemaVersion: HarnessSchemaV1, Status: HarnessStatusCompleted, Usage: &HarnessUsage{Reported: false, OutputTokens: 1}})},
		{"artifact 超长", mustJSON(t, HarnessOutput{SchemaVersion: HarnessSchemaV1, Status: HarnessStatusCompleted, Artifacts: []string{strings.Repeat("x", maxHarnessPathBytes+1)}})},
		{"artifact 空条目", mustJSON(t, HarnessOutput{SchemaVersion: HarnessSchemaV1, Status: HarnessStatusCompleted, Artifacts: []string{" "}})},
		{"requirement AC 空 id", mustJSON(t, HarnessOutput{SchemaVersion: HarnessSchemaV1, Status: HarnessStatusCompleted, RequirementSpec: &RequirementSpec{ACs: []AcceptanceCriterion{{Text: "x"}}}})},
		{"requirement AC id 重复", mustJSON(t, HarnessOutput{SchemaVersion: HarnessSchemaV1, Status: HarnessStatusCompleted, RequirementSpec: &RequirementSpec{ACs: []AcceptanceCriterion{{ID: "AC-1", Text: "a"}, {ID: "AC-1", Text: "b"}}}})},
		{"compliance 未知状态", mustJSON(t, HarnessOutput{SchemaVersion: HarnessSchemaV1, Status: HarnessStatusCompleted, ComplianceReport: &ComplianceReport{Checks: []ACCheck{{ID: "AC-1", Status: "done"}}}})},
		{"compliance implemented 无 evidence", mustJSON(t, HarnessOutput{SchemaVersion: HarnessSchemaV1, Status: HarnessStatusCompleted, ComplianceReport: &ComplianceReport{Checks: []ACCheck{{ID: "AC-1", Status: ACImplemented}}}})},
		{"compliance scope_creep 非仓内路径", mustJSON(t, HarnessOutput{SchemaVersion: HarnessSchemaV1, Status: HarnessStatusCompleted, ComplianceReport: &ComplianceReport{ScopeCreep: []ScopeCreepItem{{File: "../x"}}}})},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := ParseHarnessOutput([]byte(c.raw))
			if err == nil {
				t.Fatal("非法输出被放行")
			}
			if !errors.Is(err, ErrHarnessProtocol) {
				t.Fatalf("错误未归到 ErrHarnessProtocol：%v", err)
			}
		})
	}
}

func TestParseHarnessOutputRequirementAndCompliance(t *testing.T) {
	out, err := ParseHarnessOutput([]byte(mustJSON(t, HarnessOutput{
		SchemaVersion: HarnessSchemaV1,
		Status:        HarnessStatusCompleted,
		RequirementSpec: &RequirementSpec{
			Source: "PR 描述",
			ACs:    []AcceptanceCriterion{{ID: " AC-1 ", Text: " 登录可用 "}},
		},
		ComplianceReport: &ComplianceReport{
			Checks: []ACCheck{{ID: " AC-1 ", Status: "IMPLEMENTED", Evidence: " auth/login.go:12 "}},
		},
	})))
	if err != nil {
		t.Fatalf("合法 R1/R3 段被拒：%v", err)
	}
	if out.RequirementSpec.ACs[0].ID != "AC-1" || out.RequirementSpec.ACs[0].Text != "登录可用" {
		t.Fatalf("requirement 未归一：%+v", out.RequirementSpec)
	}
	if out.ComplianceReport.Checks[0].Status != ACImplemented || out.ComplianceReport.Checks[0].Evidence != "auth/login.go:12" {
		t.Fatalf("compliance 未归一：%+v", out.ComplianceReport)
	}
}

func TestParseHarnessOutputTooManyFindings(t *testing.T) {
	findings := make([]HarnessFinding, maxHarnessFindings+1)
	for i := range findings {
		findings[i] = HarnessFinding{File: "a.go", Line: 1, Severity: "low", Comment: "x"}
	}
	_, err := ParseHarnessOutput([]byte(mustJSON(t, HarnessOutput{
		SchemaVersion: HarnessSchemaV1, Status: HarnessStatusCompleted, Findings: findings,
	})))
	if !errors.Is(err, ErrHarnessProtocol) {
		t.Fatalf("超量 findings 未判协议违规：%v", err)
	}
}

func TestParseHarnessOutputUsageReportedZero(t *testing.T) {
	out, err := ParseHarnessOutput([]byte(mustJSON(t, HarnessOutput{
		SchemaVersion: HarnessSchemaV1,
		Status:        HarnessStatusCompleted,
		Usage:         &HarnessUsage{Reported: true},
	})))
	if err != nil {
		t.Fatalf("reported=true 全零应合法：%v", err)
	}
	if out.Usage == nil || !out.Usage.Reported {
		t.Fatal("usage 丢失")
	}
}

func TestParseHarnessOutputSeverityAliases(t *testing.T) {
	cases := map[string]string{
		"CRITICAL": "critical",
		"blocker":  "critical",
		"error":    "high",
		"warning":  "medium",
		"info":     "low",
		"严重":       "high",
	}
	for input, want := range cases {
		out, err := ParseHarnessOutput([]byte(findingJSON(HarnessFinding{
			File: "a.go", Line: 1, Severity: input, Comment: "x",
		})))
		if err != nil {
			t.Fatalf("别名 %q 被拒：%v", input, err)
		}
		if got := out.Findings[0].Severity; got != want {
			t.Fatalf("别名 %q 归一为 %q，期望 %q", input, got, want)
		}
	}
}

func TestCapTextKeepsUTF8Boundary(t *testing.T) {
	// 「中」3 字节；limit=4 会切在字符中间，必须回退到边界。
	got := capText("中中中", 4)
	if !utf8.ValidString(got) {
		t.Fatalf("capText 产出非法 UTF-8：%q", got)
	}
	if !strings.HasSuffix(got, "…") {
		t.Fatalf("超限应带省略号：%q", got)
	}
	if got == "中中中" {
		t.Fatal("超限未截断")
	}
}

func findingJSON(f HarnessFinding) string {
	raw, _ := json.Marshal(HarnessOutput{
		SchemaVersion: HarnessSchemaV1,
		Status:        HarnessStatusCompleted,
		Findings:      []HarnessFinding{f},
	})
	return string(raw)
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("测试夹具序列化失败：%v", err)
	}
	return string(raw)
}
