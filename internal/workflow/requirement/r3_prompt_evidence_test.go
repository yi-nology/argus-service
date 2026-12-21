package requirement

import (
	"strings"
	"testing"
)

// TestR3PromptUnchangedEvidenceRule 允许兼容性保持/既有实现类 AC 引用未变更但
// 真实存在的文件证据（detail 须说明无需改动/既有实现），与代码门保持一致。
func TestR3PromptUnchangedEvidenceRule(t *testing.T) {
	for _, want := range []string{"未变更代码", "无需改动", "既有实现"} {
		if !strings.Contains(r3System, want) {
			t.Fatalf("r3System 缺约束 %q", want)
		}
	}
}
