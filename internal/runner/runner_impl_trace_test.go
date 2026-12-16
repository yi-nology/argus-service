package runner

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/yi-nology/argus/internal/plugin"
)

func traceArtifacts(t *testing.T, tc *plugin.TraceChain) map[string]string {
	t.Helper()
	raw, err := json.Marshal(tc)
	if err != nil {
		t.Fatal(err)
	}
	return map[string]string{plugin.ArtifactTraceChain: string(raw)}
}

// TestTraceSectionNoTestSurface 整仓零测试面（#220）：报告输出「测试映射：不适用」，
// 不出现 no_test_mapping；未实现 AC 的 code_missing 行仍渲染且测试列显示不适用。
func TestTraceSectionNoTestSurface(t *testing.T) {
	tc := &plugin.TraceChain{
		SourceRef:   "#220",
		TestsAbsent: true,
		Traces: []plugin.ACTrace{
			{ACID: "AC-1", CodeStatus: plugin.ACImplemented, TestStatus: plugin.TestStatusNA},
			{ACID: "AC-2", CodeStatus: plugin.ACMissing, TestStatus: plugin.TestStatusNA},
		},
		Broken: []string{"AC-2:code_missing"},
	}
	out := traceSection(traceArtifacts(t, tc))
	if !strings.Contains(out, "测试映射：不适用（仓内未见测试文件）") {
		t.Fatalf("缺不适用说明:\n%s", out)
	}
	if strings.Contains(out, "no_test_mapping") {
		t.Fatalf("零测试面不应出现 no_test_mapping:\n%s", out)
	}
	if !strings.Contains(out, "| AC-2 |  | 不适用 | missing |") {
		t.Fatalf("未实现行测试列应渲染不适用:\n%s", out)
	}
}

// TestTraceSectionNoTestSurfaceAllImplemented 全部 implemented 但零测试面时仍要输出
// 「不适用」说明（不能因 rows/broken 为空整段省略）。
func TestTraceSectionNoTestSurfaceAllImplemented(t *testing.T) {
	tc := &plugin.TraceChain{
		TestsAbsent: true,
		Traces:      []plugin.ACTrace{{ACID: "AC-1", CodeStatus: plugin.ACImplemented, TestStatus: plugin.TestStatusNA}},
	}
	out := traceSection(traceArtifacts(t, tc))
	if !strings.Contains(out, "测试映射：不适用（仓内未见测试文件）") {
		t.Fatalf("全 implemented 零测试面也应输出不适用:\n%s", out)
	}
}

// TestTraceSectionZeroDrift 旧载荷（TestsAbsent=false 且全 implemented 无断链）保持整段省略。
func TestTraceSectionZeroDrift(t *testing.T) {
	tc := &plugin.TraceChain{
		Traces: []plugin.ACTrace{{ACID: "AC-1", CodeStatus: plugin.ACImplemented, TestStatus: plugin.TestStatusInferred}},
	}
	if out := traceSection(traceArtifacts(t, tc)); out != "" {
		t.Fatalf("旧行为应整段省略，got:\n%s", out)
	}
}

// TestTraceSectionBrokenStillRenders 有测试面但未匹配：仍逐条 no_test_mapping，不出现不适用说明。
func TestTraceSectionBrokenStillRenders(t *testing.T) {
	tc := &plugin.TraceChain{
		Traces: []plugin.ACTrace{{ACID: "AC-1", CodeStatus: plugin.ACMissing, TestStatus: plugin.TestStatusNone}},
		Broken: []string{"AC-1:no_test_mapping", "AC-1:code_missing"},
	}
	out := traceSection(traceArtifacts(t, tc))
	if !strings.Contains(out, "AC-1:no_test_mapping") {
		t.Fatalf("断链应保留:\n%s", out)
	}
	if strings.Contains(out, "测试映射：不适用") {
		t.Fatalf("有测试面不应出现不适用:\n%s", out)
	}
}
