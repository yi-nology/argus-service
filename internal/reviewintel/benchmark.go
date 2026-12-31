package reviewintel

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/yi-nology/argus/internal/evalq"
)

// SchemaReportV1 benchmark 报告协议版本。
const SchemaReportV1 = "argus.review_intel.report/v1"

// HarnessConfig 一个对照 Harness/模型配置（报告按 name 排序保证幂等）。
type HarnessConfig struct {
	Name    string            `json:"name"`
	Harness string            `json:"harness,omitempty"`
	Model   string            `json:"model,omitempty"`
	Bot     string            `json:"bot,omitempty"`
	Params  map[string]string `json:"params,omitempty"`
}

// Outcome 单 case 执行结果（含成本/时延；质量计分走 evalq.ScoreResult）。
type Outcome struct {
	Verdict    string          `json:"verdict"`
	Findings   []evalq.Finding `json:"findings,omitempty"`
	TokensUsed int             `json:"tokens_used,omitempty"`
	CostUSD    float64         `json:"cost_usd,omitempty"`
	LatencyMS  float64         `json:"latency_ms,omitempty"`
}

// Executor 单 case 执行器接入点（离线 stub / 实时 harness 适配器）。
type Executor interface {
	Execute(ctx context.Context, h HarnessConfig, c evalq.Case) (Outcome, error)
}

// ExecutorFunc 函数适配器。
type ExecutorFunc func(ctx context.Context, h HarnessConfig, c evalq.Case) (Outcome, error)

// Execute 实现 Executor。
func (f ExecutorFunc) Execute(ctx context.Context, h HarnessConfig, c evalq.Case) (Outcome, error) {
	return f(ctx, h, c)
}

// ExecutorFromReviewer 把按 Harness 装配的 evalq.Reviewer 适配成 Executor：
// 复用既有 plugin/harness/eval 入口装配（真实/离线 reviewer 皆可），包内不直连 LLM。
func ExecutorFromReviewer(provider func(h HarnessConfig) evalq.Reviewer) Executor {
	return ExecutorFunc(func(ctx context.Context, h HarnessConfig, c evalq.Case) (Outcome, error) {
		if provider == nil {
			return Outcome{}, fmt.Errorf("reviewintel: reviewer provider 未装配")
		}
		rev := provider(h)
		if rev == nil {
			return Outcome{}, fmt.Errorf("reviewintel: harness %q 未装配 reviewer", h.Name)
		}
		start := time.Now()
		out, err := rev.Review(ctx, c)
		latencyMS := float64(time.Since(start).Microseconds()) / 1000.0
		if err != nil {
			return Outcome{}, err
		}
		// 时延由适配器实测（此前恒 0 会让路由成本/时延分量全部失效）；
		// evalq.Reviewer 接口不携带成本账，CostUSD 留给调用方/后续接入。
		return Outcome{Verdict: out.Verdict, Findings: out.Findings, TokensUsed: out.TokensUsed,
			LatencyMS: latencyMS}, nil
	})
}

// Options 跑批选项（离线/实时模式标注 + 可注入时钟以保证测试可复现）。
type Options struct {
	Mode        string
	DatasetName string
	// Now 可注入时钟（测试固定 generated_at）；缺省 time.Now。
	// @seam: no-reentry no-blocking panic-caller
	Now func() time.Time
}

// CaseResult 单 case benchmark 结果。
type CaseResult struct {
	CaseID   string `json:"case_id"`
	Repo     string `json:"repo,omitempty"`
	Title    string `json:"title,omitempty"`
	Language string `json:"language,omitempty"`
	Label    string `json:"label,omitempty"`
	// VerdictOnly 仅裁决口径（golden 报告文案断言夹具）：无 finding 级金标准。
	VerdictOnly bool            `json:"verdict_only,omitempty"`
	Outcome     Outcome         `json:"outcome"`
	Err         string          `json:"error,omitempty"`
	VerdictHit  bool            `json:"verdict_hit"`
	TPs         []int           `json:"tps,omitempty"`
	FNs         []int           `json:"fns,omitempty"`
	FPs         []evalq.Finding `json:"fps,omitempty"`
	Unlabeled   []evalq.Finding `json:"unlabeled,omitempty"`
	Clean       bool            `json:"clean,omitempty"`
}

// HarnessReport 单 Harness 汇总 + 逐案结果。
type HarnessReport struct {
	Config       HarnessConfig `json:"config"`
	Metrics      evalq.Metrics `json:"metrics"`
	TotalTokens  int           `json:"total_tokens"`
	TotalCostUSD float64       `json:"total_cost_usd"`
	AvgCostUSD   float64       `json:"avg_cost_usd"`
	AvgLatencyMS float64       `json:"avg_latency_ms"`
	Cases        []CaseResult  `json:"cases"`
}

// BotStat Bot 维度质量/成本/时延/人工反馈统计（报告 bots[] 与 obs gauge 同源）。
type BotStat struct {
	Bot              string  `json:"bot"`
	Harness          string  `json:"harness"`
	Model            string  `json:"model,omitempty"`
	Cases            int     `json:"cases"`
	VerdictAccuracy  float64 `json:"verdict_accuracy"`
	Precision        float64 `json:"precision"`
	Recall           float64 `json:"recall"`
	F1               float64 `json:"f1"`
	FPRate           float64 `json:"fp_rate"`
	FalsePositives   int     `json:"false_positives"`
	Unlabeled        int     `json:"unlabeled_count"`
	VerdictOnlyCases int     `json:"verdict_only_cases,omitempty"`
	TotalTokens      int     `json:"total_tokens"`
	AvgCostUSD       float64 `json:"avg_cost_usd"`
	AvgLatencyMS     float64 `json:"avg_latency_ms"`
	FeedbackTruePos  int     `json:"feedback_true_positive"`
	FeedbackFalsePos int     `json:"feedback_false_positive"`
	FeedbackFPRate   float64 `json:"feedback_fp_rate"`
}

// Report benchmark 可复现报告（JSON/Markdown 双形态）。
type Report struct {
	SchemaVersion string    `json:"schema_version"`
	GeneratedAt   time.Time `json:"generated_at"`
	Mode          string    `json:"mode,omitempty"`
	Dataset       string    `json:"dataset,omitempty"`
	DatasetDigest string    `json:"dataset_digest"`
	Cases         int       `json:"cases"`
	// VerdictOnlyCases 仅评裁决、不参与 finding 级指标（真实 Finding.Kind 金标准）的用例数。
	VerdictOnlyCases int             `json:"verdict_only_cases,omitempty"`
	Harnesses        []HarnessReport `json:"harnesses"`
	Bots             []BotStat       `json:"bots"`
	Feedback         FeedbackStats   `json:"feedback"`
}

// Run 在固定数据集上串行执行全部 Harness 并聚合报告。幂等性：
// cases 按 id 排序、configs 按 name 排序；同一输入两次运行（固定时钟）字节一致。
func Run(ctx context.Context, ds *Dataset, harnesses []HarnessConfig, exec Executor, opts Options) (*Report, error) {
	if ds == nil || len(ds.Cases) == 0 {
		return nil, fmt.Errorf("reviewintel: 数据集为空")
	}
	if exec == nil {
		return nil, fmt.Errorf("reviewintel: Executor 未装配")
	}
	if len(harnesses) == 0 {
		return nil, fmt.Errorf("reviewintel: 至少需要一个 Harness 配置")
	}
	// 数据集已排序校验；此处再复制排序一次，防调用方手改。
	cases := slices.Clone(ds.Cases)
	slices.SortFunc(cases, func(a, b evalq.Case) int { return strings.Compare(a.ID, b.ID) })
	for i := 1; i < len(cases); i++ {
		if cases[i].ID == cases[i-1].ID {
			return nil, fmt.Errorf("reviewintel: case id 重复: %s", cases[i].ID)
		}
	}
	cfgs := slices.Clone(harnesses)
	slices.SortFunc(cfgs, func(a, b HarnessConfig) int { return strings.Compare(a.Name, b.Name) })
	for i := range cfgs {
		if strings.TrimSpace(cfgs[i].Name) == "" {
			return nil, fmt.Errorf("reviewintel: harness 配置缺 name")
		}
		if i > 0 && cfgs[i].Name == cfgs[i-1].Name {
			return nil, fmt.Errorf("reviewintel: harness 配置 name 重复: %s", cfgs[i].Name)
		}
	}
	now := time.Now
	if opts.Now != nil {
		now = opts.Now
	}
	digest := ds.Digest
	if digest == "" {
		tmp := *ds
		tmp.Cases = cases
		if err := tmp.finalize(); err != nil {
			return nil, err
		}
		digest = tmp.Digest
	}
	verdictOnly := 0
	for i := range cases {
		if cases[i].VerdictOnly {
			verdictOnly++
		}
	}
	rep := &Report{
		SchemaVersion:    SchemaReportV1,
		GeneratedAt:      now().UTC(),
		Mode:             strings.TrimSpace(opts.Mode),
		Dataset:          strings.TrimSpace(opts.DatasetName),
		DatasetDigest:    digest,
		Cases:            len(cases),
		VerdictOnlyCases: verdictOnly,
		Feedback:         SummarizeAnnotations(ds.Annotations),
	}
	harnessScores := make([][]evalq.CaseResult, 0, len(cfgs))
	for _, cfg := range cfgs {
		hr := HarnessReport{Config: cfg, Cases: make([]CaseResult, 0, len(cases))}
		evalResults := make([]evalq.CaseResult, 0, len(cases))
		for _, c := range cases {
			out, err := exec.Execute(ctx, cfg, c)
			evOut := evalq.Outcome{Verdict: out.Verdict, Findings: out.Findings, TokensUsed: out.TokensUsed}
			scored := evalq.ScoreResult(c, evOut, err)
			evalResults = append(evalResults, scored)
			cr := CaseResult{
				CaseID: c.ID, Repo: c.Repo, Title: c.Title, Language: c.Language, Label: c.Label,
				VerdictOnly: scored.VerdictOnly,
				Outcome:     out, VerdictHit: scored.VerdictHit, TPs: scored.TPs, FNs: scored.FNs,
				FPs: scored.FPs, Unlabeled: scored.Unlabeled, Clean: scored.Clean,
			}
			if err != nil {
				cr.Err = err.Error()
				cr.Outcome = Outcome{}
			}
			hr.Cases = append(hr.Cases, cr)
			hr.TotalTokens += out.TokensUsed
			hr.TotalCostUSD += out.CostUSD
			hr.AvgLatencyMS += out.LatencyMS
		}
		hr.Metrics = evalq.Score(evalResults)
		if n := len(cases); n > 0 {
			hr.AvgCostUSD = hr.TotalCostUSD / float64(n)
			hr.AvgLatencyMS /= float64(n)
		}
		rep.Harnesses = append(rep.Harnesses, hr)
		harnessScores = append(harnessScores, evalResults)
	}
	rep.Bots = aggregateBots(rep.Harnesses, harnessScores, rep.Feedback)
	return rep, nil
}

// aggregateBots 按 (bot, harness, model) 聚合 Bot 维度；bot 缺省回退 config.name。
// harnessScores 与 harnesses 同序（Run 内已算好的逐案 evalq.CaseResult，保留金标准
// 上下文用于 TP/FP/FN 与 clean 判定，不二次丢期望字段）。
func aggregateBots(harnesses []HarnessReport, harnessScores [][]evalq.CaseResult, fb FeedbackStats) []BotStat {
	type key struct{ bot, harness, model string }
	type agg struct {
		results []evalq.CaseResult
		tokens  int
		cost    float64
		latency float64
		cases   int
	}
	groups := map[key]*agg{}
	for hi, hr := range harnesses {
		bot := strings.TrimSpace(hr.Config.Bot)
		if bot == "" {
			bot = strings.TrimSpace(hr.Config.Name)
		}
		harness := strings.TrimSpace(hr.Config.Harness)
		if harness == "" {
			harness = strings.TrimSpace(hr.Config.Name)
		}
		k := key{bot: bot, harness: harness, model: strings.TrimSpace(hr.Config.Model)}
		g := groups[k]
		if g == nil {
			g = &agg{}
			groups[k] = g
		}
		if hi < len(harnessScores) {
			g.results = append(g.results, harnessScores[hi]...)
		}
		g.tokens += hr.TotalTokens
		g.cost += hr.TotalCostUSD
		g.latency += hr.AvgLatencyMS * float64(len(hr.Cases))
		g.cases += len(hr.Cases)
	}
	out := make([]BotStat, 0, len(groups))
	for k, g := range groups {
		m := evalq.Score(g.results)
		bs := BotStat{
			Bot: k.bot, Harness: k.harness, Model: k.model, Cases: g.cases,
			VerdictAccuracy: m.VerdictAccuracy, Precision: m.Precision, Recall: m.Recall,
			F1: m.F1, FPRate: m.CleanCaseFPRate,
			FalsePositives: m.Confusion.FP, Unlabeled: m.Unlabeled,
			VerdictOnlyCases: m.VerdictOnlyCases,
			TotalTokens:      g.tokens,
		}
		if g.cases > 0 {
			bs.AvgCostUSD = g.cost / float64(g.cases)
			bs.AvgLatencyMS = g.latency / float64(g.cases)
		}
		// 人工标注按 bot（可选 harness/model 收窄）合入 Bot 维度统计。
		for _, fbBucket := range fb.ByBot {
			if fbBucket.Bot != k.bot {
				continue
			}
			if fbBucket.Harness != "" && fbBucket.Harness != k.harness {
				continue
			}
			if fbBucket.Model != "" && fbBucket.Model != k.model {
				continue
			}
			bs.FeedbackTruePos += fbBucket.TruePositive
			bs.FeedbackFalsePos += fbBucket.FalsePositive
		}
		bs.FeedbackFPRate = ratio(bs.FeedbackFalsePos, bs.FeedbackTruePos+bs.FeedbackFalsePos)
		out = append(out, bs)
	}
	slices.SortFunc(out, func(a, b BotStat) int {
		if c := strings.Compare(a.Bot, b.Bot); c != 0 {
			return c
		}
		if c := strings.Compare(a.Harness, b.Harness); c != 0 {
			return c
		}
		return strings.Compare(a.Model, b.Model)
	})
	return out
}

// WriteJSON 机器可读报告（2 空格缩进 + 尾换行，便于 fixture 字节断言）。
func (rep *Report) WriteJSON(w io.Writer) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(rep)
}

// WriteMarkdown 人读摘要：总表 + Bot 表 + 人工反馈表 + 逐案明细。
func (rep *Report) WriteMarkdown(w io.Writer) error {
	var b strings.Builder
	fmt.Fprintf(&b, "# Review Intelligence Harness Benchmark 报告\n\n")
	fmt.Fprintf(&b, "- 生成时间：%s\n", rep.GeneratedAt.Format(time.RFC3339))
	fmt.Fprintf(&b, "- 模式：%s\n", orDash(rep.Mode))
	fmt.Fprintf(&b, "- 数据集：%s（digest `%s`，%d 条 case）\n", orDash(rep.Dataset), rep.DatasetDigest, rep.Cases)
	if rep.VerdictOnlyCases > 0 {
		fmt.Fprintf(&b, "- 口径：其中 %d 条为 verdict-only（仅参与 verdict 准确率，不参与 finding 级 TP/FP/FN 与干净误报率；finding 指标只消费真实 Finding.Kind 金标准）\n", rep.VerdictOnlyCases)
	}
	fmt.Fprintf(&b, "- 报告协议：%s\n\n", rep.SchemaVersion)
	b.WriteString("## Harness 汇总\n\n")
	b.WriteString("| Harness | 模型 | Bot | Verdict 命中率 | Precision | Recall | F1 | 干净误报率 | 平均成本(USD) | 平均时延(ms) | Tokens |\n")
	b.WriteString("|---|---|---|---|---|---|---|---|---|---|---|\n")
	for _, h := range rep.Harnesses {
		m := h.Metrics
		fmt.Fprintf(&b, "| %s | %s | %s | %.3f | %.3f | %.3f | %.3f | %.3f | %.4f | %.1f | %d |\n",
			h.Config.Name, orDash(h.Config.Model), orDash(h.Config.Bot), m.VerdictAccuracy,
			m.Precision, m.Recall, m.F1, m.CleanCaseFPRate, h.AvgCostUSD, h.AvgLatencyMS, h.TotalTokens)
	}
	b.WriteString("\n## Bot 质量\n\n")
	b.WriteString("| Bot | Harness | 模型 | Cases | 准确率 | Precision | Recall | F1 | 误报率 | 反馈TP | 反馈FP | 反馈误报率 | 平均成本(USD) | 平均时延(ms) |\n")
	b.WriteString("|---|---|---|---|---|---|---|---|---|---|---|---|---|---|\n")
	for _, s := range rep.Bots {
		fmt.Fprintf(&b, "| %s | %s | %s | %d | %.3f | %.3f | %.3f | %.3f | %.3f | %d | %d | %.3f | %.4f | %.1f |\n",
			s.Bot, s.Harness, orDash(s.Model), s.Cases, s.VerdictAccuracy, s.Precision, s.Recall,
			s.F1, s.FPRate, s.FeedbackTruePos, s.FeedbackFalsePos, s.FeedbackFPRate,
			s.AvgCostUSD, s.AvgLatencyMS)
	}
	b.WriteString("\n## 人工反馈标注\n\n")
	fmt.Fprintf(&b, "总计 %d 条：true_positive=%d，false_positive=%d，other=%d，反馈误报率=%.3f\n\n",
		rep.Feedback.Total, rep.Feedback.TruePositive, rep.Feedback.FalsePositive,
		rep.Feedback.Other, rep.Feedback.FPRate)
	if len(rep.Feedback.ByBot) > 0 {
		b.WriteString("| Bot | Harness | 模型 | TP | FP | Other | 总计 | FP 率 |\n")
		b.WriteString("|---|---|---|---|---|---|---|---|\n")
		for _, fb := range rep.Feedback.ByBot {
			fmt.Fprintf(&b, "| %s | %s | %s | %d | %d | %d | %d | %.3f |\n",
				orDash(fb.Bot), orDash(fb.Harness), orDash(fb.Model),
				fb.TruePositive, fb.FalsePositive, fb.Other, fb.Total, fb.FPRate)
		}
		b.WriteString("\n")
	}
	b.WriteString("## 逐案结果\n\n")
	for _, h := range rep.Harnesses {
		fmt.Fprintf(&b, "### %s\n\n", h.Config.Name)
		b.WriteString("| Case | Verdict 命中 | 错误 | 命中(TP) | 漏检(FN) | 误报(FP) | 未标注 | Tokens | 成本(USD) | 时延(ms) |\n")
		b.WriteString("|---|---|---|---|---|---|---|---|---|---|\n")
		for _, c := range h.Cases {
			fmt.Fprintf(&b, "| %s | %t | %s | %d | %d | %d | %d | %d | %.4f | %.1f |\n",
				c.CaseID, c.VerdictHit, orDash(c.Err), len(c.TPs), len(c.FNs),
				len(c.FPs), len(c.Unlabeled), c.Outcome.TokensUsed, c.Outcome.CostUSD, c.Outcome.LatencyMS)
		}
		b.WriteString("\n")
	}
	_, err := io.WriteString(w, b.String())
	return err
}

func orDash(s string) string {
	if strings.TrimSpace(s) == "" {
		return "-"
	}
	return s
}
