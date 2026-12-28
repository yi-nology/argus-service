package obs

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/oekit/metrics"
	"github.com/prometheus/client_golang/prometheus/testutil"
)

func writeIntelReportFixture(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "intel-report.json")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

const intelReportFixture = `{
  "schema_version": "argus.review_intel.report/v1",
  "generated_at": "2026-12-28T00:00:00Z",
  "cases": 5,
  "bots": [
    {
      "bot": "bot-strong", "harness": "correctness", "model": "strong-v1",
      "cases": 5, "verdict_accuracy": 1, "precision": 1, "recall": 1, "f1": 1,
      "fp_rate": 0, "avg_cost_usd": 0.012, "avg_latency_ms": 80, "feedback_fp_rate": 0
    },
    {
      "bot": "bot-fast", "harness": "correctness", "model": "fast-v1",
      "cases": 5, "verdict_accuracy": 0.2, "precision": 0, "recall": 0, "f1": 0,
      "fp_rate": 1, "avg_cost_usd": 0.002, "avg_latency_ms": 15, "feedback_fp_rate": 1
    }
  ]
}`

func TestRefreshIntelReport(t *testing.T) {
	path := writeIntelReportFixture(t, intelReportFixture)
	if err := RefreshIntelReport(path); err != nil {
		t.Fatalf("RefreshIntelReport: %v", err)
	}
	labels := map[string]string{"bot": "bot-strong", "harness": "correctness", "model": "strong-v1"}
	if got := testutil.ToFloat64(evalBotCases.With(labels)); got != 5 {
		t.Fatalf("cases=%v, want 5", got)
	}
	if got := testutil.ToFloat64(evalBotVerdictAccuracy.With(labels)); got != 1 {
		t.Fatalf("accuracy=%v, want 1", got)
	}
	if got := testutil.ToFloat64(evalBotAvgCost.With(labels)); got != 0.012 {
		t.Fatalf("avg_cost=%v, want 0.012", got)
	}
	if got := testutil.ToFloat64(evalBotAvgLatency.With(labels)); got != 80 {
		t.Fatalf("avg_latency=%v, want 80", got)
	}
	fast := map[string]string{"bot": "bot-fast", "harness": "correctness", "model": "fast-v1"}
	if got := testutil.ToFloat64(evalBotFPRate.With(fast)); got != 1 {
		t.Fatalf("fast fp_rate=%v, want 1", got)
	}
	if got := testutil.ToFloat64(evalBotFeedbackFPRate.With(fast)); got != 1 {
		t.Fatalf("fast feedback_fp_rate=%v, want 1", got)
	}
	// 2026-12-28T00:00:00Z unix 秒
	if got := testutil.ToFloat64(evalIntelReportTimestamp); got != 1798416000 {
		t.Fatalf("timestamp=%v, want 1798416000", got)
	}
	// 再次刷新为更小报告：旧 Bot 标签序列不残留（整体 Reset）
	path2 := writeIntelReportFixture(t, `{"generated_at":"2026-12-28T01:00:00Z","bots":[{"bot":"bot-only","harness":"correctness","model":"m","cases":1,"verdict_accuracy":0.5}]}`)
	if err := RefreshIntelReport(path2); err != nil {
		t.Fatalf("RefreshIntelReport 2: %v", err)
	}
	if got := testutil.ToFloat64(evalBotCases.With(labels)); got != 0 {
		t.Fatalf("旧 bot-strong 序列应被 Reset，got %v", got)
	}
	if got := testutil.ToFloat64(evalBotVerdictAccuracy.With(map[string]string{"bot": "bot-only", "harness": "correctness", "model": "m"})); got != 0.5 {
		t.Fatalf("新 bot accuracy=%v, want 0.5", got)
	}
}

func TestRefreshIntelReportErrors(t *testing.T) {
	if err := RefreshIntelReport(filepath.Join(t.TempDir(), "missing.json")); !errors.Is(err, fs.ErrNotExist) || !IsNotExistRefreshErr(err) {
		t.Fatalf("缺失文件应可识别 fs.ErrNotExist: %v", err)
	}
	if err := RefreshIntelReport(writeIntelReportFixture(t, "{bad")); err == nil {
		t.Fatal("非法 JSON 应报错")
	}
	if err := RefreshIntelReport(writeIntelReportFixture(t, `{"generated_at":"not-a-time","bots":[]}`)); err == nil {
		t.Fatal("非法时间应报错")
	}
}

func TestIntelBotGaugesRegistered(t *testing.T) {
	ensureObsInitialized()
	path := writeIntelReportFixture(t, intelReportFixture)
	if err := RefreshIntelReport(path); err != nil {
		t.Fatalf("RefreshIntelReport: %v", err)
	}
	mfs, err := metrics.Registry.Gather()
	if err != nil {
		t.Fatalf("Gather: %v", err)
	}
	seen := map[string]bool{}
	for _, mf := range mfs {
		if strings.HasPrefix(mf.GetName(), "argus_eval_bot_") ||
			mf.GetName() == "argus_eval_intel_report_timestamp_seconds" {
			seen[mf.GetName()] = true
		}
	}
	for _, want := range []string{
		"argus_eval_bot_cases_total", "argus_eval_bot_verdict_accuracy",
		"argus_eval_bot_precision", "argus_eval_bot_recall", "argus_eval_bot_f1",
		"argus_eval_bot_fp_rate", "argus_eval_bot_avg_cost_usd",
		"argus_eval_bot_avg_latency_ms", "argus_eval_bot_feedback_fp_rate",
		"argus_eval_intel_report_timestamp_seconds",
	} {
		if !seen[want] {
			t.Errorf("Registry 缺少指标 %s（未注册或未暴露）", want)
		}
	}
}
