package reportview

import (
	"strings"
	"testing"
)

// #221 未审文件清单可见性：有截断时报告含清单；无截断零漂移。
func TestRenderUnreviewedFiles(t *testing.T) {
	rep := Report{
		TaskID: "t1", HeadSHA: "h", Version: "v",
		UnreviewedFiles: []string{"dir/big.go", "dir/other.go"},
	}
	out := Render(rep)
	if !strings.Contains(out, "未审文件") || !strings.Contains(out, "dir/big.go") {
		t.Fatalf("报告缺未审文件清单: %s", out)
	}
	blank := Render(Report{TaskID: "t1", HeadSHA: "h", Version: "v"})
	if strings.Contains(blank, "未审文件") {
		t.Fatalf("无截断不应出现未审文件段: %s", blank)
	}
}
