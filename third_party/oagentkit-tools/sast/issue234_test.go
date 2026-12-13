package sast

// 2026-12-11 巡检回归（tools#234）：并行面 panic 后 ToolResult 不得静默消失——
// 零值结果（Tool 空、Err nil）混入产出，消费方分不出「跑完且干净」与「崩了」。
// panic 必须收编成该工具自己的 Err，工具名照旧可定位。

import (
	"context"
	"testing"
	"time"

	"github.com/oekit/concurrency/async"
	"github.com/oekit/pkg/errors"
)

// panicLogger 在 Info 时 panic——制造扫描工具内部 panic 的确定性注入点
// （gitleaks 跑完后的 log.Info 落在工具执行路径内）。
type panicLogger struct{}

func (panicLogger) Info(string, ...any) { panic("boom") }
func (panicLogger) Warn(string, ...any) { panic("boom") }

// TestScanPanicBecomesErr 并行面 panic → 该工具结果带 Err。
func TestScanPanicBecomesErr(t *testing.T) {
	dir := t.TempDir()
	bin := fakeBin(t, dir, "gitleaks", `
while [ $# -gt 0 ]; do
  if [ "$1" = "--report-path" ]; then printf '%s' '[]' > "$2"; fi
  shift
done
exit 0
`)
	results := Scan(context.Background(),
		Config{GitleaksBin: bin, Timeout: 30 * time.Second}, dir, "", nil, panicLogger{})
	if len(results) != 1 {
		t.Fatalf("应产出 1 个结果: %+v", results)
	}
	res := results[0]
	if res.Err == nil {
		t.Fatalf("panic 必须收编为 Err（不得静默消失）: %+v", res)
	}
	// 工具名不得失真——消费方要能定位「崩了哪个工具」。
	if res.Tool != "gitleaks" {
		t.Fatalf("工具名应保留: %+v", res)
	}
	// panic 身份可辨（errors.As 到 *async.PanicError）。
	var pe *async.PanicError
	if !errors.As(res.Err, &pe) {
		t.Fatalf("Err 应可 errors.As 到 *async.PanicError: %v", res.Err)
	}
}

// TestScanToolPanicAndNormal scanTool 的两条路径：panic 收编 / 正常原样透传。
func TestScanToolPanicAndNormal(t *testing.T) {
	res := scanTool("gitleaks", func() ToolResult { panic("boom") })
	if res.Err == nil || res.Tool != "gitleaks" {
		t.Fatalf("panic 应收编为带工具名的 Err: %+v", res)
	}
	ok := scanTool("semgrep", func() ToolResult {
		return ToolResult{Tool: "semgrep", Findings: []Finding{{Tool: "semgrep"}}}
	})
	if ok.Err != nil || len(ok.Findings) != 1 {
		t.Fatalf("正常路径应原样透传: %+v", ok)
	}
}
