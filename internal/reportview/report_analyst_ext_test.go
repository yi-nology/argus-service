package reportview

import (
	"strings"
	"testing"

	"github.com/yi-nology/argus/internal/domain"
	"github.com/yi-nology/argus/internal/plugin"
	"github.com/yi-nology/argus/internal/reporttmpl"
)

func extAnalystReport() Report {
	r := analystFixture()
	r.Summary = "R2 摘要：本次改动做了什么。"
	r.Project = "yi-nology/argus-service"
	r.Branch = "feat/deep-review"
	r.BaseBranch = "main"
	r.CommitCount = 3
	r.ScaleFiles, r.ScaleAdditions, r.ScaleDeletions = 4, 120, 30
	r.CIStatus = "success"
	r.Analyst.Summary = &plugin.ChangeSummary{
		Features: []string{"新增深度报告三列表"},
		Fixes:    []string{"修复计数口径"},
		Tests:    []string{"补齐单测"},
	}
	r.Analyst.Impact = &plugin.ImpactMatrix{
		Callers: "仅 reportview 内部调用", Tests: "单测覆盖",
	}
	r.Analyst.RiskGrades = []plugin.RiskGrade{{Level: "高", Note: "a.rs:444 口径变更"}}
	r.Analyst.Checked = &plugin.CheckedSection{
		Callers: "已核调用方", Discussions: "认可已有意见 1 条",
	}
	r.Analyst.Design.Blocking = true
	r.Analyst.Design.FirstMove = "先修 R1 口径"
	r.Analyst.Design.KeepAsIs = true
	return r
}

// #212 输出契约：结论计数、头表、三列表、已核、结构裁决字段。
func TestRenderAnalystContract212(t *testing.T) {
	out := Render(extAnalystReport())
	for _, want := range []string{
		"| 项目 | 分支 | 规模 | 提交 | 流水线 | head |",
		"yi-nology/argus-service", "feat/deep-review → main", "4 文件（+120/−30）", "✅ CI 通过",
		"（2 阻塞 / 2 建议）",
		"### 变更总结", "R2 摘要：本次改动做了什么。", "**功能**", "新增深度报告三列表",
		"### 影响面（语义七维）", "**调用方**", "**测试兜底**：单测覆盖",
		"### 设计风险分级", "| 高 |", "a.rs:444 口径变更",
		"### 已核", "**调用方**：已核调用方", "**已有讨论**：认可已有意见 1 条",
		"| 位置 | 问题 | 改法 |",
		"**阻塞合入**：是", "**如果只做一件事**：先修 R1 口径", "**保留现状**：是",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("深度报告缺 %q:\n%s", want, out)
		}
	}
	// 三列表在风险与坏味两组都出现。
	if n := strings.Count(out, "| 位置 | 问题 | 改法 |"); n != 2 {
		t.Fatalf("三列表计数 = %d, want 2", n)
	}
}

// #210/#212 N=0 纪律：无新增数据时不渲染新段（standard/minimal 零漂移）。
func TestRenderAnalystExtN0Omitted(t *testing.T) {
	r := analystFixture() // 无 Summary/Project/Branch/CommitCount/新 Analyst 字段
	out := Render(r)
	for _, bad := range []string{"### 变更总结", "### 影响面（语义七维）", "### 设计风险分级", "### 已核"} {
		if strings.Contains(out, bad) {
			t.Fatalf("N=0 段应省略 %q:\n%s", bad, out)
		}
	}
	// 计数行始终输出（规则可复算）。
	if !strings.Contains(out, "（2 阻塞 / 2 建议）") {
		t.Fatalf("结论行缺阻塞/建议计数:\n%s", out)
	}
}

// 长内容表格降级：单元格截断留痕，不撑爆表格；明细保留完整评语。
func TestRenderProblemTableCellTruncation(t *testing.T) {
	long := strings.Repeat("很长的问题描述", 10)
	r := Report{
		TaskID: "t", Template: reporttmpl.Analyst, VerdictText: "💬 有意见",
		Findings: []domain.Finding{{File: "a.go", Line: 9, Severity: "medium", Comment: long,
			SuggestedFix: long, By: "correctness"}},
	}
	out := Render(r)
	if !strings.Contains(out, "… |") {
		t.Fatalf("表格单元格超长应截断留痕:\n%s", out)
	}
	// 明细块保留完整评语。
	if !strings.Contains(out, long) {
		t.Fatalf("明细块丢失完整评语:\n%s", out)
	}
}

// #210 standard 可选折叠展示 R2 摘要；无摘要时零漂移。
func TestStandardSummaryFold(t *testing.T) {
	base := Report{TaskID: "t", VerdictText: "✅ 通过"}
	if out := Render(base); strings.Contains(out, "变更总结（R2）") {
		t.Fatalf("无摘要不应渲染折叠段:\n%s", out)
	}
	withSum := base
	withSum.Summary = "摘要内容"
	out := Render(withSum)
	if !strings.Contains(out, "<details><summary>变更总结（R2）</summary>") || !strings.Contains(out, "摘要内容") {
		t.Fatalf("有摘要应折叠展示:\n%s", out)
	}
}

// minimal 模板不受新字段影响。
func TestMinimalZeroDriftWithExtData(t *testing.T) {
	r := extAnalystReport()
	r.Template = reporttmpl.Minimal
	out := Render(r)
	for _, bad := range []string{"变更总结", "影响面", "已核", "项目 |"} {
		if strings.Contains(out, bad) {
			t.Fatalf("minimal 不应含 %q:\n%s", bad, out)
		}
	}
}
