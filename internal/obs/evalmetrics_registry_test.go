package obs

// #330 回归：两个 golden 评测 GaugeVec 必须注册进 metrics.Registry，否则
// RefreshEvalResults 写值后 /metrics 的 Gather 仍看不到它们。

import (
	"strings"
	"testing"

	"github.com/oekit/metrics"
)

func TestEvalGaugesRegisteredInRegistry(t *testing.T) {
	ensureObsInitialized()
	path := writeEvalFixture(t, `{
  "generated_at": "2026-09-18T12:00:00+08:00",
  "model": "registry-check", "total": 4, "passed": 3, "pass_rate": 0.75, "done": true,
  "metrics": {"clean_total": 2, "clean_approve": 1, "false_positives": 3, "boundary_total": 1, "boundary_hits": 1}
}`)
	if err := RefreshEvalResults(path); err != nil {
		t.Fatalf("刷新失败: %v", err)
	}
	mfs, err := metrics.Registry.Gather()
	if err != nil {
		t.Fatalf("Gather 失败: %v", err)
	}
	got := map[string]float64{}
	for _, mf := range mfs {
		if !strings.HasPrefix(mf.GetName(), "argus_eval_") {
			continue
		}
		for _, m := range mf.GetMetric() {
			got[mf.GetName()] += m.GetGauge().GetValue()
		}
	}
	want := map[string]float64{
		"argus_eval_verdict_match_ratio":       0.75,
		"argus_eval_cases_total":               4,
		"argus_eval_cases_passed":              3,
		"argus_eval_results_timestamp_seconds": 1789704000,
		"argus_eval_false_positives":           3,
		"argus_eval_clean_approve":             1,
	}
	for name, wantV := range want {
		v, ok := got[name]
		if !ok {
			t.Errorf("Registry 缺少指标 %s（未注册或未暴露）", name)
			continue
		}
		if v != wantV {
			t.Errorf("%s = %v, want %v", name, v, wantV)
		}
	}
}
