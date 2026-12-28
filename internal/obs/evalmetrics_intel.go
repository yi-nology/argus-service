package obs

// Review Intelligence V15 Bot 维度评测指标（#350）：benchmark 报告由
// `make eval-intel`（离线/CI）或线上跑批落盘 JSON；服务侧周期加载后以 gauge
// 暴露——按 bot/harness/model 维度看准确率/精确率/召回率/F1/误报率/成本/时延，
// 与既有 argus_eval_*（golden 口径）同面抓取。eval 不在服务进程内执行，旁路形态。

import (
	"encoding/json"
	"fmt"
	"os"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

var (
	// Bot 维度指标统一标签 {bot,harness,model}；每次刷新整体 Reset，旧序列不残留。
	evalBotCases = prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "argus_eval_bot_cases_total", Help: "Bot 维度评测用例数（最近一次完整 benchmark 报告，V15 #350）",
	}, []string{"bot", "harness", "model"})
	evalBotVerdictAccuracy = prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "argus_eval_bot_verdict_accuracy", Help: "Bot 维度 verdict 命中率（最近一次完整 benchmark 报告）",
	}, []string{"bot", "harness", "model"})
	evalBotPrecision = prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "argus_eval_bot_precision", Help: "Bot 维度 Precision（受限标注口径，evalq 单源）",
	}, []string{"bot", "harness", "model"})
	evalBotRecall = prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "argus_eval_bot_recall", Help: "Bot 维度 Recall（evalq 单源）",
	}, []string{"bot", "harness", "model"})
	evalBotF1 = prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "argus_eval_bot_f1", Help: "Bot 维度 F1（evalq 单源）",
	}, []string{"bot", "harness", "model"})
	evalBotFPRate = prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "argus_eval_bot_fp_rate", Help: "Bot 维度干净样例误报率（clean_case_fp_rate）",
	}, []string{"bot", "harness", "model"})
	evalBotAvgCost = prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "argus_eval_bot_avg_cost_usd", Help: "Bot 维度平均每 case 成本（USD）",
	}, []string{"bot", "harness", "model"})
	evalBotAvgLatency = prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "argus_eval_bot_avg_latency_ms", Help: "Bot 维度平均每 case 时延（ms）",
	}, []string{"bot", "harness", "model"})
	evalBotFeedbackFPRate = prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "argus_eval_bot_feedback_fp_rate", Help: "Bot 维度人工反馈误报率（FP/(TP+FP)；无标注置 0）",
	}, []string{"bot", "harness", "model"})
	evalIntelReportTimestamp = prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "argus_eval_intel_report_timestamp_seconds", Help: "Review Intelligence benchmark 报告生成时间（unix 秒）",
	})
)

// evalMetricCollectors 评测面全部 gauge 收集器（既有 golden 口径 + V15 Bot 维度）：
// 集中登记让 obs.go Init 保持单行清单、不撑爆文件行数阈值（#330/#350）。
func evalMetricCollectors() []prometheus.Collector {
	return []prometheus.Collector{
		evalMatchRatio, evalCasesTotal, evalCasesPassed, evalResultsTimestamp, evalFalsePositives, evalCleanApprove,
		evalBotCases, evalBotVerdictAccuracy, evalBotPrecision, evalBotRecall, evalBotF1, evalBotFPRate,
		evalBotAvgCost, evalBotAvgLatency, evalBotFeedbackFPRate, evalIntelReportTimestamp,
	}
}

// intelReportMetrics benchmark 报告最小解析面（与 internal/reviewintel Report
// JSON 字段对齐；obs 不依赖业务包，保持观测层零反向依赖）。
type intelReportMetrics struct {
	GeneratedAt   string `json:"generated_at"`
	SchemaVersion string `json:"schema_version"`
	Bots          []struct {
		Bot             string  `json:"bot"`
		Harness         string  `json:"harness"`
		Model           string  `json:"model"`
		Cases           int     `json:"cases"`
		VerdictAccuracy float64 `json:"verdict_accuracy"`
		Precision       float64 `json:"precision"`
		Recall          float64 `json:"recall"`
		F1              float64 `json:"f1"`
		FPRate          float64 `json:"fp_rate"`
		AvgCostUSD      float64 `json:"avg_cost_usd"`
		AvgLatencyMS    float64 `json:"avg_latency_ms"`
		FeedbackFPRate  float64 `json:"feedback_fp_rate"`
	} `json:"bots"`
}

// RefreshIntelReport 加载 benchmark 报告 JSON 并刷新 Bot 维度 gauge。
// 文件不存在返回 fs.ErrNotExist 包装错误（未跑过评测属常态，调用方静默）；
// 解析/时间错误返回 error 且不覆盖旧值（先解析全量校验再 Reset/写入）。
func RefreshIntelReport(path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("读 Review Intelligence 报告: %w", err)
	}
	var r intelReportMetrics
	if err := json.Unmarshal(data, &r); err != nil {
		return fmt.Errorf("解析 Review Intelligence 报告: %w", err)
	}
	ts, err := time.Parse(time.RFC3339, r.GeneratedAt)
	if err != nil {
		return fmt.Errorf("解析 benchmark 生成时间 %q: %w", r.GeneratedAt, err)
	}
	// 全量 Reset 后写入：报告是最近一次完整 benchmark 的快照，旧 Bot 标签不残留。
	evalBotCases.Reset()
	evalBotVerdictAccuracy.Reset()
	evalBotPrecision.Reset()
	evalBotRecall.Reset()
	evalBotF1.Reset()
	evalBotFPRate.Reset()
	evalBotAvgCost.Reset()
	evalBotAvgLatency.Reset()
	evalBotFeedbackFPRate.Reset()
	for _, b := range r.Bots {
		labels := prometheus.Labels{"bot": b.Bot, "harness": b.Harness, "model": b.Model}
		evalBotCases.With(labels).Set(float64(b.Cases))
		evalBotVerdictAccuracy.With(labels).Set(b.VerdictAccuracy)
		evalBotPrecision.With(labels).Set(b.Precision)
		evalBotRecall.With(labels).Set(b.Recall)
		evalBotF1.With(labels).Set(b.F1)
		evalBotFPRate.With(labels).Set(b.FPRate)
		evalBotAvgCost.With(labels).Set(b.AvgCostUSD)
		evalBotAvgLatency.With(labels).Set(b.AvgLatencyMS)
		evalBotFeedbackFPRate.With(labels).Set(b.FeedbackFPRate)
	}
	evalIntelReportTimestamp.Set(float64(ts.Unix()))
	return nil
}
