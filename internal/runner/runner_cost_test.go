package runner

import (
	"math"
	"testing"

	"github.com/oagentkit/llm"
	"github.com/oagentkit/llm/port"

	"github.com/yi-nology/argus/internal/plugin"
)

// TestCacheAdjustedInput 缓存命中输入单价摊薄（v3.180.0 成本口径修正）。
// cached 是命中前缀缓存的 prompt token（cacheRatio=0.1 便宜得多）；
// 摊薄后 InputPerM = 全价×(uncached + cached×ratio)/prompt，token 计数保持真实。
func TestCacheAdjustedInput(t *testing.T) {
	const full = 100.0
	cases := []struct {
		name       string
		prompt     int
		cached     int
		cacheRatio float64
		want       float64
	}{
		{"无缓存命中=全价", 1000, 0, 0.1, full},
		{"prompt 为零=全价", 0, 0, 0.1, full},
		{"全命中 ratio 0.1 → 0.1×全价", 1000, 1000, 0.1, full * 0.1},
		{"半命中 ratio 0.1 → 0.55×全价", 1000, 500, 0.1, full * 0.55},
		{"ratio 1.0 不折扣=全价", 1000, 1000, 1.0, full},
		{"cached 超 prompt 钳回 → 全命中", 1000, 2000, 0.1, full * 0.1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := cacheAdjustedInput(full, tc.prompt, tc.cached, tc.cacheRatio)
			if math.Abs(got-tc.want) > 1e-9 {
				t.Fatalf("cacheAdjustedInput(%v,%d,%d,%v): want %v, got %v",
					full, tc.prompt, tc.cached, tc.cacheRatio, tc.want, got)
			}
		})
	}
}

// TestRecordPricedCachedExposesHitRatio 接上游 llm v0.17.0 的 RecordPricedCached：
// cached 落进 CostRecord.CachedTokens、CacheHitRatio() 可派生。缓存折扣仍由
// cacheAdjustedInput 在 Price 层摊薄（上游 Price 哲学：折扣由调用方表达）。
func TestRecordPricedCachedExposesHitRatio(t *testing.T) {
	ct := llm.NewCostTracker()
	const inputPer1K = 1.0
	// 一次调用：1000 prompt、400 命中缓存、0 completion。
	ratio := 0.1
	adj := cacheAdjustedInput(inputPer1K*1000, 1000, 400, ratio)
	price := port.Price{InputPerM: adj, OutputPerM: 0}
	ct.RecordPricedCached("m", "", 1000, 400, 0, price)

	recs := ct.Records()
	if recs[0].CachedTokens != 400 {
		t.Fatalf("cached 应落 CostRecord: got %d want 400", recs[0].CachedTokens)
	}
	// 成本反映缓存折扣：命中部分按 ratio 摊薄 → 等效 prompt = 600+400×0.1=640
	wantCost := 640.0 / 1e6 * (inputPer1K * 1000)
	if math.Abs(recs[0].CostUSD-wantCost) > 1e-9 {
		t.Fatalf("成本应含缓存折扣: got %v want %v", recs[0].CostUSD, wantCost)
	}
	// CacheHitRatio = Σcached/Σprompt = 400/1000
	s := ct.Summary()["m"]
	if math.Abs(s.CacheHitRatio()-0.4) > 1e-9 {
		t.Fatalf("命中率: got %v want 0.4", s.CacheHitRatio())
	}
}

// TestUsageCostStage 成本记录归因 Stage（V13-c 报告成本分解）：wf_step 归因
// 标签（编排层 llm.WithUsageLabels 注入）优先 → wf:<step>；其次通用 stage
// 标签；无标签 = 空（未归因不硬凑）。
func TestUsageCostStage(t *testing.T) {
	cases := []struct {
		name   string
		labels map[string]string
		want   string
	}{
		{"wf_step 归因", map[string]string{"wf_step": "sec", "agent": "bot"}, "wf:sec"},
		{"wf_step 空白退 stage", map[string]string{"wf_step": "  ", "stage": "R3"}, "R3"},
		{"仅 stage", map[string]string{"stage": "R1"}, "R1"},
		{"无标签未归因", nil, ""},
		{"全空白未归因", map[string]string{"wf_step": " "}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := usageCostStage(tc.labels); got != tc.want {
				t.Fatalf("usageCostStage(%v)=%q want %q", tc.labels, got, tc.want)
			}
		})
	}
}

// TestFillStepCosts 步骤成本聚合回填（V13-c 报告成本分解）：wf:<step> 记录按
// 步骤求和回填；未归因记录不摊给任何步骤；无匹配步骤保持 0 不硬凑。
func TestFillStepCosts(t *testing.T) {
	ct := llm.NewCostTracker()
	// InputPerM=1e6 → 每 prompt token $1（算式直观免心算）。
	usd1 := port.Price{InputPerM: 1e6, OutputPerM: 0}
	ct.RecordPricedCached("m", "wf:sec", 2, 0, 0, usd1)  // $2
	ct.RecordPricedCached("m", "wf:sec", 3, 0, 0, usd1)  // $3
	ct.RecordPricedCached("m", "wf:base", 5, 0, 0, usd1) // $5
	ct.RecordPricedCached("m", "", 100, 0, 0, usd1)      // 未归因 $100，不得摊进步骤

	w := &plugin.WorkflowRunSummary{Slug: "wf", Version: 1, Steps: []plugin.WorkflowStepSummary{
		{ID: "base"}, {ID: "sec"}, {ID: "ghost"},
	}}
	fillStepCosts(w, ct.Records())

	want := map[string]float64{"base": 5, "sec": 5, "ghost": 0}
	for _, st := range w.Steps {
		if math.Abs(st.CostUSD-want[st.ID]) > 1e-9 {
			t.Fatalf("步骤 %s 成本: got %v want %v", st.ID, st.CostUSD, want[st.ID])
		}
	}
	// nil 安全：无摘要/无记录不 panic。
	fillStepCosts(nil, ct.Records())
	fillStepCosts(&plugin.WorkflowRunSummary{}, nil)
}
