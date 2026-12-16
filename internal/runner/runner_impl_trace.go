// runner_impl_trace.go —— 报告预渲染辅助（追溯链段）。
// 从 runner_impl_execute.go 拆出：包内函数体保持在架构阈值（400 行）以内。
package runner

import (
	"fmt"
	"strings"

	"github.com/yi-nology/argus/internal/plugin"
)

// traceSection 追溯链段（批 F）预渲染：TraceChain 挂在 Artifacts——纯报告增强
// 零裁决影响，坏 JSON/缺位静默省段不阻断回帖。
// 报告瘦身（2026-12-03）：全 implemented 且无断链 = 与上方验收清单零增量，
// 整段省略；混合态只保留非 implemented 行（implemented 行与清单逐字重复）。
func traceSection(artifacts map[string]string) string {
	tc := plugin.TraceChainOf(artifacts)
	if tc == nil || len(tc.Traces) == 0 {
		return ""
	}
	var rows []plugin.ACTrace
	for _, tr := range tc.Traces {
		if tr.CodeStatus != plugin.ACImplemented {
			rows = append(rows, tr)
		}
	}
	if len(rows) == 0 && len(tc.Broken) == 0 && !tc.TestsAbsent {
		return ""
	}
	var tb strings.Builder
	tb.WriteString("\n<details><summary>需求追溯链（issue→AC→代码→测试）</summary>\n\n")
	if tc.SourceRef != "" {
		tb.WriteString("- 来源锚: " + tc.SourceRef + "\n")
	}
	// #220 整仓零测试面：整面说一次「不适用」，不逐条 no_test_mapping。
	if tc.TestsAbsent {
		tb.WriteString("- 测试映射：不适用（仓内未见测试文件）\n")
	}
	if len(rows) > 0 {
		tb.WriteString("\n| AC | 代码 | 测试 | 断链 |\n|---|---|---|---|\n")
		for _, tr := range rows {
			tests := tr.TestStatus
			if tr.TestStatus == plugin.TestStatusNA {
				tests = "不适用"
			}
			if len(tr.Tests) > 0 {
				tests = strings.Join(tr.Tests, ",") + "（" + tr.TestStatus + "）"
			}
			tb.WriteString(fmt.Sprintf("| %s | %s | %s | %s |\n",
				tr.ACID, strings.Join(tr.CodeFiles, ","), tests, tr.CodeStatus))
		}
	}
	if len(tc.Broken) > 0 {
		tb.WriteString("\n断链: " + strings.Join(tc.Broken, "、") + "\n")
	}
	tb.WriteString("\n</details>\n")
	return tb.String()
}
