package reviewintel

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/yi-nology/argus/internal/evalq"
)

const goldenRegressionIntel = `description: 混合数据集
cases:
  - id: intel-k
    language: intel
    repo: acme/app
    title: 口令硬编码
    label: standard
    diff: |
      diff --git a/main.go b/main.go
      --- a/main.go
      +++ b/main.go
      @@ -1 +1 @@
      -old
      +new
    expect:
      verdict: request_changes
      must_find:
        - file: main.go
          kind: hardcoded-secret
          severity: high
`

const goldenRegressionFixture = `name: 08-golden-fixture
pr:
  title: 登录口令
changed_files:
  - path: main.go
    diff: |
      diff --git a/main.go b/main.go
      --- a/main.go
      +++ b/main.go
      @@ -1 +1 @@
      -old
      +new
expect:
  verdict: request_changes
  must_find: ["R5.2", "口令硬编码"]
  must_not_find: ["R5.5"]
`

// TestGoldenFindingsAlignedWithRealFindingKind golden 报告文案断言不得伪装成
// Finding.Kind：混合数据集下真实 reviewer 输出 hardcoded-secret 时，golden 不产生
// 伪 FN/FP，finding 级指标只由结构化 intel 用例（真实 kind）贡献。
func TestGoldenFindingsAlignedWithRealFindingKind(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "cases.yaml"), []byte(goldenRegressionIntel), 0o644); err != nil {
		t.Fatal(err)
	}
	gdir := filepath.Join(dir, "golden")
	if err := os.MkdirAll(gdir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gdir, "08-golden-fixture.yaml"), []byte(goldenRegressionFixture), 0o644); err != nil {
		t.Fatal(err)
	}
	ds, err := LoadDataset(LoadOptions{Dir: dir, GoldenDir: gdir})
	if err != nil {
		t.Fatalf("LoadDataset: %v", err)
	}
	var gcase *evalq.Case
	for i := range ds.Cases {
		if ds.Cases[i].ID == "08-golden-fixture" {
			gcase = &ds.Cases[i]
		}
	}
	if gcase == nil {
		t.Fatal("golden case 未装载")
	}
	if !gcase.VerdictOnly || len(gcase.Expect.MustFind) != 0 || len(gcase.Expect.MustNotFind) != 0 {
		t.Fatalf("golden 应为 verdict-only 且不携带伪 Finding.Kind 期望: %+v", gcase)
	}
	if gcase.Expect.Verdict != evalq.VerdictRequestChanges {
		t.Fatalf("golden verdict 期望丢失: %+v", gcase.Expect)
	}

	// 模拟真实 reviewer：输出真实闭集 Finding.Kind（hardcoded-secret）与正确 verdict。
	exec := ExecutorFunc(func(_ context.Context, _ HarnessConfig, c evalq.Case) (Outcome, error) {
		return Outcome{
			Verdict: evalq.VerdictRequestChanges,
			Findings: []evalq.Finding{
				{File: "main.go", Kind: "hardcoded-secret", Severity: "high"},
			},
			TokensUsed: 10, LatencyMS: 5,
		}, nil
	})
	rep, err := Run(context.Background(), ds, []HarnessConfig{{Name: "real-like", Bot: "bot-real"}}, exec,
		Options{Mode: "test", DatasetName: "golden+mixed", Now: func() time.Time { return time.Unix(0, 0).UTC() }})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if rep.VerdictOnlyCases != 1 {
		t.Fatalf("Report.VerdictOnlyCases = %d, want 1", rep.VerdictOnlyCases)
	}
	m := rep.Harnesses[0].Metrics
	if m.Cases != 2 || m.VerdictHit != 2 || m.VerdictOnlyCases != 1 {
		t.Fatalf("用例/裁决口径不符: %+v", m)
	}
	if m.Confusion.TP != 1 || m.Confusion.FN != 0 || m.Confusion.FP != 0 || m.Unlabeled != 0 {
		t.Fatalf("finding 指标应只由真实 kind 的 intel 用例贡献（golden 不得产生伪 FN/FP）: %+v", m.Confusion)
	}
	if m.Precision != 1 || m.Recall != 1 || m.F1 != 1 || m.CleanCaseFPRate != 0 {
		t.Fatalf("混合指标不符: %+v", m)
	}
	for _, cr := range rep.Harnesses[0].Cases {
		switch cr.CaseID {
		case "08-golden-fixture":
			if !cr.VerdictOnly || !cr.VerdictHit || len(cr.TPs)+len(cr.FNs)+len(cr.FPs)+len(cr.Unlabeled) != 0 {
				t.Fatalf("golden case 结果应只含 verdict 命中: %+v", cr)
			}
		case "intel-k":
			if cr.VerdictOnly || len(cr.TPs) != 1 || len(cr.FNs) != 0 {
				t.Fatalf("intel case 应按真实 kind 命中 TP: %+v", cr)
			}
		}
	}
	if rep.Bots[0].VerdictOnlyCases != 1 {
		t.Fatalf("BotStat.VerdictOnlyCases = %d, want 1", rep.Bots[0].VerdictOnlyCases)
	}

	// golden-only 数据集：只输出 verdict 口径，finding/clean 指标全零（不再恒漏）。
	gcases, err := LoadGoldenCases(gdir)
	if err != nil {
		t.Fatalf("LoadGoldenCases: %v", err)
	}
	repG, err := Run(context.Background(), &Dataset{Cases: gcases},
		[]HarnessConfig{{Name: "golden-only"}}, exec, Options{Now: func() time.Time { return time.Unix(0, 0).UTC() }})
	if err != nil {
		t.Fatalf("Run golden-only: %v", err)
	}
	gm := repG.Harnesses[0].Metrics
	if gm.Cases != 1 || gm.VerdictHit != 1 || gm.VerdictOnlyCases != 1 ||
		gm.Confusion.TP != 0 || gm.Confusion.FN != 0 || gm.Confusion.FP != 0 || gm.CleanCaseFPRate != 0 {
		t.Fatalf("golden-only finding 指标应全零（仅 verdict）: %+v", gm)
	}
}
