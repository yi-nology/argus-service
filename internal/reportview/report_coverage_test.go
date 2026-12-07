package reportview

import (
	"strings"
	"testing"
)

func TestRenderCoverageSection(t *testing.T) {
	out := Render(Report{
		Coverage: []string{"correctness：覆盖 8/12 文件（跳过 4）"},
	})
	if !strings.Contains(out, "覆盖范围") {
		t.Fatalf("缺覆盖范围段：%s", out)
	}
	if !strings.Contains(out, "correctness：覆盖 8/12 文件") {
		t.Fatalf("覆盖注记未渲染：%s", out)
	}
}

func TestRenderDelegatedModeLabel(t *testing.T) {
	out := Render(Report{ExecutionMode: "delegated", Harness: "codex"})
	if !strings.Contains(out, "执行引擎：codex（delegated）") {
		t.Fatalf("delegated 模式标签缺失：%s", out)
	}
	if native := Render(Report{ExecutionMode: "native", Harness: "codex"}); strings.Contains(native, "执行引擎：") {
		t.Fatal("native 模式不应渲染执行引擎标签")
	}
}
