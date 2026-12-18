package dispatch

import (
	"context"
	"strings"
	"testing"

	"time"

	"github.com/oekit/logx"

	"github.com/yi-nology/argus/internal/domain"
	"github.com/yi-nology/argus/internal/plugin"
)

// 位置合并兜底：不同专家对同一 file:line 用不同措辞描述同一问题时（指纹必不同），
// 应归并为一条——severity 取高、by 并列、意见拼接保留双方视角。
// 场景原型：PR#11 实测 correctness(HIGH) 与 security(MEDIUM) 各报一条相同的
// os.Args[1][:10] 切片越界，旧逻辑按 file+comment 精确指纹去重拦不住。
func TestMergeGroupsSameLocationAcrossPlugins(t *testing.T) {
	m := NewMerger(nil, logx.Nop())
	mf, err := m.Merge(context.Background(), regretTestPR(), "t1",
		[]Outcome{
			{Name: "correctness", Result: &plugin.Result{Findings: []domain.Finding{
				{File: "main.go", Line: 19, Severity: plugin.SeverityHigh,
					Comment: "os.Args[1][:10] 切片越界 panic"},
			}}},
			{Name: "security", Result: &plugin.Result{Findings: []domain.Finding{
				{File: "main.go", Line: 19, Severity: plugin.SeverityMedium,
					Comment: "参数长度未校验，短参数将触发 slice bounds out of range"},
			}}},
		}, time.Now(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(mf.Findings) != 1 {
		t.Fatalf("同位置应合并为 1 条，实际 %d: %+v", len(mf.Findings), mf.Findings)
	}
	f := mf.Findings[0]
	if f.Severity != plugin.SeverityHigh {
		t.Fatalf("severity 应取高(high)，实际 %s", f.Severity)
	}
	if !strings.Contains(f.By, "correctness") || !strings.Contains(f.By, "security") {
		t.Fatalf("by 应并列双方插件，实际 %q", f.By)
	}
	if !strings.Contains(f.Comment, "切片越界") || !strings.Contains(f.Comment, "参数长度未校验") {
		t.Fatalf("意见应保留双方视角: %q", f.Comment)
	}
}

// 控制组：同文件不同行号不合并（相邻行常是两个真实的不同问题）；
// 不同文件同行也不合并。
func TestMergeKeepsDistinctLocationsSeparate(t *testing.T) {
	m := NewMerger(nil, logx.Nop())
	mf, err := m.Merge(context.Background(), regretTestPR(), "t1",
		[]Outcome{
			{Name: "correctness", Result: &plugin.Result{Findings: []domain.Finding{
				{File: "a.go", Line: 31, Severity: plugin.SeverityMedium, Comment: "问题甲"},
				{File: "b.go", Line: 19, Severity: plugin.SeverityMedium, Comment: "问题乙"},
			}}},
			{Name: "security", Result: &plugin.Result{Findings: []domain.Finding{
				{File: "a.go", Line: 32, Severity: plugin.SeverityLow, Comment: "问题甲的变体"},
			}}},
		}, time.Now(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(mf.Findings) != 3 {
		t.Fatalf("不同位置应保持独立，实际 %d: %+v", len(mf.Findings), mf.Findings)
	}
}

// TestMergeDeduplicatesRedundantLongComments 回归 43 生产 dubbo.rs:459 / basic.vue:337：
// 两专家在同位置写两篇高度同义的 200+ 字分析时，只合署名不拼双份全文。
func TestMergeDeduplicatesRedundantLongComments(t *testing.T) {
	c1 := "错误计数并没有真正落在黑名单判定之内，本 PR 声明的目的未达成。新增的 match info.resp_status 与前面的闭合花括号处于同一层级，位于黑名单 if 块之外执行，被黑名单丢弃的响应仍会执行 inc_req_err/inc_resp_err 污染错误指标。修法：把 match 整体移入黑名单 if 块内。"
	c2 := "新增的错误计数块并没有落在黑名单判定之内，本 PR 声明的目的没有达成。diff 上下文显示闭合黑名单 if 块之后才插入 match info.resp_status，位于黑名单 if 块之外。后果：命中黑名单的响应仍会执行 inc_req_err/inc_resp_err 污染错误指标。修复：把该 match 块移入黑名单 if 块之内。"
	m := NewMerger(nil, logx.Nop())
	mf, err := m.Merge(context.Background(), regretTestPR(), "t-dup",
		[]Outcome{
			{Name: "correctness", Result: &plugin.Result{Findings: []domain.Finding{
				{File: "dubbo.rs", Line: 459, Severity: plugin.SeverityMedium, Comment: c1},
			}}},
			{Name: "security", Result: &plugin.Result{Findings: []domain.Finding{
				{File: "dubbo.rs", Line: 459, Severity: plugin.SeverityHigh, Comment: c2, SuggestedFix: "move inside if"},
			}}},
		}, time.Now(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(mf.Findings) != 1 {
		t.Fatalf("应合并为 1 条: %d", len(mf.Findings))
	}
	f := mf.Findings[0]
	if f.By != "correctness,security" || f.Severity != plugin.SeverityHigh {
		t.Fatalf("署名与高严重度应合并: by=%q sev=%q", f.By, f.Severity)
	}
	if strings.Contains(f.Comment, "同位置补充") {
		t.Fatalf("高相似长评语不应拼出双份复读: %q", f.Comment)
	}
	if f.SuggestedFix != "move inside if" {
		t.Fatalf("主条目缺 SuggestedFix 时应补齐: %q", f.SuggestedFix)
	}
}

// #251 回归：同位置合并（子串早退 / 互补拼接）都不能丢后到 finding 的 SuggestedFix。
func TestMergeKeepLaterSuggestedFix(t *testing.T) {
	m := NewMerger(nil, logx.Nop())
	mf, err := m.Merge(context.Background(), regretTestPR(), "t-fix",
		[]Outcome{{Name: "correctness", Result: &plugin.Result{Findings: []domain.Finding{
			// 子串包含（早退分支）：后到带 SuggestedFix
			{File: "a.go", Line: 10, Severity: plugin.SeverityMedium, Comment: "切片越界"},
			{File: "a.go", Line: 10, Severity: plugin.SeverityHigh, Comment: "切片越界风险", SuggestedFix: "bound := len(os.Args[1])"},
			// 互补评语（拼接分支）：后到带 SuggestedFix
			{File: "b.go", Line: 20, Severity: plugin.SeverityMedium, Comment: "参数未校验"},
			{File: "b.go", Line: 20, Severity: plugin.SeverityMedium, Comment: "入参长度未检查", SuggestedFix: "if len(arg) < 10 { return }"},
		}}}},
		time.Now(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(mf.Findings) != 2 {
		t.Fatalf("应按位置合并为 2 条: %+v", mf.Findings)
	}
	byFile := map[string]domain.Finding{}
	for _, f := range mf.Findings {
		byFile[f.File] = f
	}
	if byFile["a.go"].SuggestedFix != "bound := len(os.Args[1])" {
		t.Fatalf("子串早退分支丢 SuggestedFix: %+v", byFile["a.go"])
	}
	if byFile["b.go"].SuggestedFix != "if len(arg) < 10 { return }" {
		t.Fatalf("互补拼接分支丢 SuggestedFix: %+v", byFile["b.go"])
	}
}
