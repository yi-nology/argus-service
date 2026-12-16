package reportview

import (
	"fmt"
	"strings"

	"github.com/oagentkit/guardx/fence"
)

// unreviewedNoteMax 未审文件清单在报告中最多逐条列出的数量。
const unreviewedNoteMax = 30

// unreviewedLine 未审文件清单单行摘要（带上限与「其余 N 个」）。
func unreviewedLine(files []string) string {
	if len(files) == 0 {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "未审文件（因 diff 长度预算未纳入本次审查，%d 个）：", len(files))
	for i, f := range files {
		if i >= unreviewedNoteMax {
			fmt.Fprintf(&b, " …其余 %d 个", len(files)-unreviewedNoteMax)
			break
		}
		if i > 0 {
			b.WriteString("、")
		}
		b.WriteString(fence.EscapeUntrusted(f))
	}
	return b.String()
}
