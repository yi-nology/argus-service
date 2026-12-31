// Package reviewintel_test —— V15 benchmark 端到端夹具测试：装载 eval/intel
// （+ 复用 eval/golden）→ 两种 Harness 可复现对比 → JSON/Markdown 报告 fixture。
package reviewintel_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yi-nology/argus/internal/evalq"
	"github.com/yi-nology/argus/internal/reviewintel"
)

const (
	exampleJSON = "../../eval/intel/example-report.json"
	exampleMD   = "../../eval/intel/example-report.md"
)

func fixedNow() time.Time { return time.Date(2026, 12, 28, 0, 0, 0, 0, time.UTC) }

// fixtureExecutor 确定性对照执行器：strong 按金标准全命中；fast 漏检金标准
// must_find 且在干净样例上报噪声（制造可断言的 FP/漏检/成本/时延差异）。
func fixtureExecutor() reviewintel.Executor {
	return reviewintel.ExecutorFunc(func(_ context.Context, h reviewintel.HarnessConfig, c evalq.Case) (reviewintel.Outcome, error) {
		if h.Name == "harness-b-fast" {
			out := reviewintel.Outcome{Verdict: c.Expect.Verdict, TokensUsed: 40, CostUSD: 0.002, LatencyMS: 15}
			if c.Label == evalq.LabelKnownFP {
				out.Verdict = "comment"
				out.Findings = []evalq.Finding{{File: "mathutil/add.go", Kind: "style-nit", Severity: "low"}}
				return out, nil
			}
			return out, nil // standard/known_miss：verdict 命中但全部 must_find 漏检
		}
		out := reviewintel.Outcome{Verdict: c.Expect.Verdict, TokensUsed: 120, CostUSD: 0.012, LatencyMS: 80}
		for _, e := range c.Expect.MustFind {
			out.Findings = append(out.Findings, evalq.Finding(e))
		}
		return out, nil
	})
}

func exampleHarnesses() []reviewintel.HarnessConfig {
	return []reviewintel.HarnessConfig{
		{Name: "harness-b-fast", Harness: "correctness", Model: "fast-v1", Bot: "bot-fast",
			Params: map[string]string{"temperature": "0"}},
		{Name: "harness-a-strong", Harness: "correctness", Model: "strong-v1", Bot: "bot-strong",
			Params: map[string]string{"temperature": "0"}},
	}
}

func renderReport(t *testing.T, rep *reviewintel.Report) (string, string) {
	t.Helper()
	var jb, mb strings.Builder
	if err := rep.WriteJSON(&jb); err != nil {
		t.Fatalf("WriteJSON: %v", err)
	}
	if err := rep.WriteMarkdown(&mb); err != nil {
		t.Fatalf("WriteMarkdown: %v", err)
	}
	return jb.String(), mb.String()
}

// TestExampleReportMatchesFixture 固定场景可复现断言：同数据集同执行器两次运行
// 字节一致，且与入库示例报告 fixture 同步（环境变量 ARGUS_INTEL_UPDATE_EXAMPLE=1
// 时重写 fixture）。
func TestExampleReportMatchesFixture(t *testing.T) {
	ds, err := reviewintel.LoadDataset(reviewintel.LoadOptions{Dir: "../../eval/intel"})
	if err != nil {
		t.Fatalf("LoadDataset: %v", err)
	}
	opts := reviewintel.Options{Mode: "stub", DatasetName: "eval/intel", Now: fixedNow}
	rep1, err := reviewintel.Run(context.Background(), ds, exampleHarnesses(), fixtureExecutor(), opts)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	rep2, err := reviewintel.Run(context.Background(), ds, exampleHarnesses(), fixtureExecutor(), opts)
	if err != nil {
		t.Fatal(err)
	}
	j1, m1 := renderReport(t, rep1)
	j2, _ := renderReport(t, rep2)
	if j1 != j2 {
		t.Fatal("同数据集 + 同执行器两次运行报告应字节一致（可复现）")
	}
	// 关键断言：两 Harness 质量/成本/时延/误报可区分
	if len(rep1.Harnesses) != 2 {
		t.Fatalf("harnesses=%d, want 2", len(rep1.Harnesses))
	}
	strong, fast := rep1.Harnesses[0], rep1.Harnesses[1]
	if strong.Metrics.VerdictAccuracy != 1 || strong.Metrics.Recall != 1 || strong.Metrics.Confusion.FN != 0 {
		t.Fatalf("strong 应全命中: %+v", strong.Metrics)
	}
	if fast.Metrics.Confusion.FN == 0 || fast.Metrics.CleanCaseFPRate != 1 {
		t.Fatalf("fast 应有漏检 + 干净误报: %+v", fast.Metrics)
	}
	if strong.AvgCostUSD <= fast.AvgCostUSD || strong.AvgLatencyMS <= fast.AvgLatencyMS {
		t.Fatalf("strong 成本/时延应高于 fast: strong=%+v fast=%+v", strong, fast)
	}
	if rep1.Feedback.Total != 5 || rep1.Feedback.TruePositive != 3 || rep1.Feedback.FalsePositive != 2 {
		t.Fatalf("人工反馈标注汇总不符: %+v", rep1.Feedback)
	}
	if len(rep1.Bots) != 2 || rep1.Bots[0].Bot != "bot-fast" || rep1.Bots[1].Bot != "bot-strong" {
		t.Fatalf("Bot 维度不符: %+v", rep1.Bots)
	}
	if rep1.Bots[0].FeedbackFalsePos != 2 || rep1.Bots[0].FeedbackFPRate != 1 {
		t.Fatalf("bot-fast 反馈统计不符: %+v", rep1.Bots[0])
	}
	if rep1.Bots[1].FeedbackTruePos != 3 || rep1.Bots[1].FeedbackFPRate != 0 {
		t.Fatalf("bot-strong 反馈统计不符: %+v", rep1.Bots[1])
	}
	if os.Getenv("ARGUS_INTEL_UPDATE_EXAMPLE") == "1" {
		if err := os.WriteFile(exampleJSON, []byte(j1), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(exampleMD, []byte(m1), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for path, got := range map[string]string{exampleJSON: j1, exampleMD: m1} {
		want, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("读取 fixture %s: %v（可用 ARGUS_INTEL_UPDATE_EXAMPLE=1 go test ./test/reviewintel 生成）", path, err)
		}
		if string(want) != got {
			t.Fatalf("%s 与确定性运行产物不一致（先删差异或更新 fixture）", path)
		}
	}
}

// TestGoldenReuseAndReproducibility 复用 eval/golden 夹具：加载 ≥50 条、摘要稳定、
// 两种执行器两次运行字节一致；打桩产物写 eval/results/（gitignore artifact 面）。
func TestGoldenReuseAndReproducibility(t *testing.T) {
	ds, err := reviewintel.LoadDataset(reviewintel.LoadOptions{
		Dir:       "../../eval/intel",
		GoldenDir: "../../eval/golden",
	})
	if err != nil {
		t.Fatalf("LoadDataset: %v", err)
	}
	if len(ds.Cases) < 55 {
		t.Fatalf("cases=%d，golden 复用后应 ≥55", len(ds.Cases))
	}
	goldenCount := 0
	for _, c := range ds.Cases {
		if strings.HasPrefix(c.Source, "eval/golden/") {
			goldenCount++
		}
	}
	if goldenCount < 50 {
		t.Fatalf("golden 转换 case 数=%d，应 ≥50", goldenCount)
	}
	for _, c := range ds.Cases {
		if strings.HasPrefix(c.Source, "eval/golden/") && (!c.VerdictOnly || len(c.Expect.MustFind) != 0 || len(c.Expect.MustNotFind) != 0) {
			t.Fatalf("golden case 应为 verdict-only 且不得携带伪 Finding.Kind 金标准: %+v", c)
		}
	}
	opts := reviewintel.Options{Mode: "stub", DatasetName: "eval/intel+eval/golden", Now: fixedNow}
	rep1, err := reviewintel.Run(context.Background(), ds, exampleHarnesses(), fixtureExecutor(), opts)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	rep2, err := reviewintel.Run(context.Background(), ds, exampleHarnesses(), fixtureExecutor(), opts)
	if err != nil {
		t.Fatal(err)
	}
	j1, m1 := renderReport(t, rep1)
	j2, _ := renderReport(t, rep2)
	if j1 != j2 {
		t.Fatal("golden 复用集两次运行应字节一致")
	}
	if rep1.DatasetDigest != ds.Digest || rep1.Cases != len(ds.Cases) {
		t.Fatalf("报告 digest/cases 不符: %+v", rep1)
	}
	if rep1.VerdictOnlyCases != goldenCount {
		t.Fatalf("Report.VerdictOnlyCases=%d, want %d", rep1.VerdictOnlyCases, goldenCount)
	}
	for _, h := range rep1.Harnesses {
		if h.Config.Name == "harness-a-strong" && h.Metrics.Confusion.FN != 0 {
			t.Fatalf("strong 不应有 finding 漏检（golden 报告文案断言不再伪造成 kind）: %+v", h.Metrics)
		}
	}
	outDir := filepath.Join("..", "..", "eval", "results")
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outDir, "intel-stub.json"), []byte(j1), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outDir, "intel-stub.md"), []byte(m1), 0o644); err != nil {
		t.Fatal(err)
	}
}
