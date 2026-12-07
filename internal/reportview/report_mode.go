package reportview

import (
	"strings"

	"github.com/oagentkit/guardx/fence"
)

// executionModeLine delegated 模式的执行引擎标签（V11 B3）；native 返回空。
func executionModeLine(r Report) string {
	if r.ExecutionMode != "delegated" {
		return ""
	}
	name := strings.TrimSpace(r.Harness)
	if name == "" {
		name = "unknown"
	}
	return "> 执行引擎：" + fence.EscapeUntrusted(name) + "（delegated）"
}
