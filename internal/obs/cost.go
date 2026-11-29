package obs

import (
	"sync/atomic"

	"github.com/prometheus/client_golang/prometheus"
)

// llmCostUSD LLM 成本累计（美元）：model 标签按调用时模型名；单价未配恒 0。
var llmCostUSD = prometheus.NewCounterVec(prometheus.CounterOpts{
	Name: "argus_llm_cost_usd_total", Help: "LLM 成本累计（美元；单价未配时恒 0）",
}, []string{"model", "tenant"})

// 成本单价（美元 / 1K token）与 LLM 成本累计指标（G6 配套）：
// config ARGUS_LLM_COST_PROMPT_PER_1K / ARGUS_LLM_COST_COMPLETION_PER_1K 注入
// （bootstrap 装配时 SetCostRates）；未配（0）时 argus_llm_cost_usd_total 恒 0。

var (
	costPromptPer1K     atomic.Pointer[float64]
	costCompletionPer1K atomic.Pointer[float64]
)

// SetCostRates 注入 LLM 成本单价（bootstrap 装配时调用一次；nil-safe）。
func SetCostRates(promptPer1K, completionPer1K float64) {
	p := promptPer1K
	c := completionPer1K
	costPromptPer1K.Store(&p)
	costCompletionPer1K.Store(&c)
}

// CostRates 读当前成本单价（未注入时 0,0）。
func CostRates() (promptPer1K, completionPer1K float64) {
	if p := costPromptPer1K.Load(); p != nil {
		promptPer1K = *p
	}
	if c := costCompletionPer1K.Load(); c != nil {
		completionPer1K = *c
	}
	return promptPer1K, completionPer1K
}
