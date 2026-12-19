// service_console.go —— 质量控制台（#27，v7.1 生产运营）：GET /console
// 自包含 HTML 页。数据全部来自既有聚合面（StatsOverview/UsageMonthly/
// obs.ConsoleMetrics），零新表——验收线「数据全部来自既有 API 聚合」。
// 行过滤：stats/usage 复用 AuthorizeRowFilter（约束 token 见约束内行）；
// Registry 计数是进程级全局量（无仓维度），与 /metrics 同口径透出。
//
// 渲染纪律（v9.11 去手写轮）：HTML 一律走 html/template（自动转义、布局
// 在 console_template.html），本文件只组 view model——不再手拼标签/手写
// html.EscapeString。
package service

import (
	"bytes"
	"context"
	"embed"
	"fmt"
	"html/template"
	"net/http"
	"slices"

	"github.com/yi-nology/argus/internal/obs"
	"github.com/yi-nology/argus/internal/qconsole"
	"github.com/yi-nology/argus/internal/storage"
)

//go:embed console_template.html
var consoleFS embed.FS

var consoleTmpl = template.Must(template.ParseFS(consoleFS, "console_template.html"))

// consoleCard 概览卡（k=标题 v=数值 tone=ok|bad|warn|空）。
type consoleCard struct {
	K, V, Tone string
}

// consoleFailureRow 失败归类一行。
type consoleFailureRow struct {
	Kind, Dim string
	Count     int
}

// consoleRepoRow 按仓明细一行。
type consoleRepoRow struct {
	Platform, Owner, Repo          string
	TasksDone, Approved, Commented int64
	Rejected, Tokens, Suppressed   int64
	TokensText                     string
}

// consoleLangRow 分语言质量一行。
type consoleLangRow struct {
	Language, CFP, FP, Miss string
}

// consoleView 控制台 view model（模板唯一数据源）。
type consoleView struct {
	Subtitle  string
	Days      int
	Query     string
	Sort      string
	RepoTotal int
	RepoShown int
	Overview  struct {
		TasksDone    any
		VerdictLine  string
		CommentRatio string
		Suppressed   any
		RepoCount    any
	}
	UsageAvailable bool
	UsageCards     []consoleCard
	FailureRows    []consoleFailureRow
	FixLoopCards   []consoleCard
	Trend          *struct {
		Model, GeneratedAt, Stability string
		UnlabeledNote                 string
	}
	TrendCards    []consoleCard
	TrendLangRows []consoleLangRow
	RepoRows      []consoleRepoRow
	RepoEmpty     string
}

// QualityConsoleHTML 质量控制台页（text/html，模板渲染）。
// 聚合四面：审查概览（误报抑制/verdict 分布）/ 月度 Token 消费 / 失败原因
// 归类（Registry 计数）/ 修复闭环有效率（fix_verify 分母 × fix_push 分子）。
func (s *Service) QualityConsoleHTML(ctx context.Context) (string, int) {
	return qualityConsoleHTML(s, ctx)
}

// buildConsoleView 把聚合数据摊成模板 view（与旧 render* 语义逐项对齐）。
func buildConsoleView(stats map[string]any, usage map[string]any, ms []obs.ConsoleMetric, trend *qconsole.EvalTrend) consoleView {
	var v consoleView

	v.Overview.TasksDone = stats["tasks_done"]
	vd, _ := stats["verdicts"].(map[string]int64)
	total := vd["approve"] + vd["comment"] + vd["request_changes"]
	if total == 0 {
		total = 1
	}
	v.Overview.VerdictLine = fmt.Sprintf("%d / %d / %d", vd["approve"], vd["comment"], vd["request_changes"])
	v.Overview.CommentRatio = fmt.Sprintf("%.1f%%", float64(vd["comment"])/float64(total)*100)
	v.Overview.Suppressed = stats["findings_suppressed"]
	v.Overview.RepoCount = stats["repo_count"]

	// Token 消费（三口径 + 预算）。
	if usage != nil {
		v.UsageAvailable = true
		if t, ok := usage["total"]; ok {
			v.UsageCards = append(v.UsageCards, consoleCard{"配额账（done 口径）", formatCountAny(t), ""})
		}
		if t, ok := usage["real_total"]; ok {
			v.UsageCards = append(v.UsageCards, consoleCard{"实销（逐调用）", formatCountAny(t), "warn"})
		}
		if t, ok := usage["reserved_total"]; ok {
			v.UsageCards = append(v.UsageCards, consoleCard{"活跃预留", formatCountAny(t), ""})
		}
		if t, ok := usage["budget"]; ok && t != nil {
			v.UsageCards = append(v.UsageCards, consoleCard{"月度预算", formatBudgetAny(t), ""})
		}
	}

	// 失败归类（进程累计指标）。
	for _, m := range ms {
		switch m.Name {
		case "argus_tasks_total":
			if m.Labels["status"] != storage.StatusFailed {
				continue
			}
			v.FailureRows = append(v.FailureRows, consoleFailureRow{
				"任务失败", orDash(m.Labels["platform"]) + "/" + orDash(m.Labels["kind"]), int(m.Value),
			})
		case "argus_budget_exceeded_total":
			v.FailureRows = append(v.FailureRows, consoleFailureRow{
				"预算超限拒绝", "ledger=" + orDash(m.Labels["ledger"]), int(m.Value),
			})
		case "argus_llm_failovers_total":
			v.FailureRows = append(v.FailureRows, consoleFailureRow{
				"LLM 主→备切换", orDash(m.Labels["stage"]), int(m.Value),
			})
		case "argus_plugin_failures_total":
			v.FailureRows = append(v.FailureRows, consoleFailureRow{
				"插件失败", orDash(m.Labels["plugin"]), int(m.Value),
			})
		case "argus_qa_failures_total":
			v.FailureRows = append(v.FailureRows, consoleFailureRow{
				"评论链路失败", orDash(m.Labels["reason"]), int(m.Value),
			})
		case "argus_comment_post_failures_total":
			v.FailureRows = append(v.FailureRows, consoleFailureRow{
				"回帖失败", orDash(m.Labels["kind"]), int(m.Value),
			})
		}
	}

	// 修复闭环（fix_verify 分母 × fix_push 分子）。
	var verifyPassed, verifyFailed, pushOK, pushFail float64
	for _, m := range ms {
		switch m.Name {
		case "argus_fix_verify_total":
			if m.Labels["result"] == "passed" {
				verifyPassed += m.Value
			} else {
				verifyFailed += m.Value
			}
		case "argus_fix_push_total":
			switch m.Labels["result"] {
			case "pushed", "cr_created":
				pushOK += m.Value
			default:
				pushFail += m.Value
			}
		}
	}
	verifyTotal := verifyPassed + verifyFailed
	v.FixLoopCards = append(v.FixLoopCards, consoleCard{
		"沙箱验证 通过/尝试",
		fmt.Sprintf("%d / %d", int(verifyPassed), int(verifyTotal)), "",
	})
	if verifyTotal > 0 {
		v.FixLoopCards = append(v.FixLoopCards, consoleCard{
			"验证通过率", fmt.Sprintf("%.1f%%", verifyPassed/verifyTotal*100),
			tone(verifyPassed/verifyTotal, 0.8, 0.5),
		})
	} else {
		v.FixLoopCards = append(v.FixLoopCards, consoleCard{"验证通过率", "—（暂无验证记录）", ""})
	}
	pushTotal := pushOK + pushFail
	if pushTotal > 0 {
		v.FixLoopCards = append(v.FixLoopCards, consoleCard{
			"推送成功率（分子/尝试）",
			fmt.Sprintf("%.1f%% (%d/%d)", pushOK/pushTotal*100, int(pushOK), int(pushTotal)),
			tone(pushOK/pushTotal, 0.8, 0.5),
		})
	} else {
		v.FixLoopCards = append(v.FixLoopCards, consoleCard{"推送成功率", "—（暂无推送记录）", ""})
	}

	// 质量趋势（评测基线）。
	if trend != nil {
		v.Trend = &struct {
			Model, GeneratedAt, Stability string
			UnlabeledNote                 string
		}{
			Model:       orDash(trend.Model),
			GeneratedAt: trend.GeneratedAt.Format("2006-01-02 15:04"),
			Stability:   fmt.Sprintf("%.3f", trend.Stability),
		}
		if trend.Overall.Unlabeled > 0 {
			v.Trend.UnlabeledNote = fmt.Sprintf(
				"未标注多报 %d 条（受限标注口径，待人工标注判 FP 或有效新发现）", trend.Overall.Unlabeled)
		}
		o := trend.Overall
		v.TrendCards = []consoleCard{
			{"干净误报率", fmt.Sprintf("%.1f%%", o.CFP*100), tone(1-o.CFP, 0.8, 0.5)},
			{"误报率（历史）", fmt.Sprintf("%.1f%%", o.FP*100), tone(1-o.FP, 0.8, 0.5)},
			{"漏检率（Miss）", fmt.Sprintf("%.1f%%", o.Miss*100), tone(1-o.Miss, 0.9, 0.7)},
			{"精确率（受限）", fmt.Sprintf("%.1f%%", o.P*100), tone(o.P, 0.8, 0.6)},
			{"召回率", fmt.Sprintf("%.1f%%", o.R*100), tone(o.R, 0.9, 0.7)},
			{"裁决稳定性", fmt.Sprintf("%.1f%%", trend.Stability*100), tone(trend.Stability, 0.9, 0.7)},
		}
		for _, l := range trend.ByLanguage {
			v.TrendLangRows = append(v.TrendLangRows, consoleLangRow{
				Language: orDash(l.Language),
				CFP:      fmt.Sprintf("%.1f%%", l.CFP*100),
				FP:       fmt.Sprintf("%.1f%%", l.FP*100),
				Miss:     fmt.Sprintf("%.1f%%", l.Miss*100),
			})
		}
	}

	// 按仓明细。
	if repos, ok := stats["repos"].([]storage.RepoStats); ok {
		if len(repos) == 0 {
			v.RepoEmpty = "窗口内无任务"
		} else {
			slices.SortFunc(repos, func(a, b storage.RepoStats) int {
				return cmpInt64(b.Tokens, a.Tokens) // Token 降序
			})
			for _, r := range repos {
				v.RepoRows = append(v.RepoRows, consoleRepoRow{
					Platform: r.Platform, Owner: r.Owner, Repo: r.Repo,
					TasksDone: r.TasksDone, Approved: r.Approved, Commented: r.Commented,
					Rejected: r.Rejected, Tokens: r.Tokens, Suppressed: r.Suppressed,
					TokensText: formatCompactInt(r.Tokens),
				})
			}
		}
	} else {
		v.RepoEmpty = "明细不可用"
	}
	return v
}

// cmpInt64 int64 降序比较（slices.SortFunc 用）。
func cmpInt64(a, b int64) int {
	switch {
	case a > b:
		return -1
	case a < b:
		return 1
	default:
		return 0
	}
}

// evalTrend 评测基线投影（#27 质量趋势数据源）。
func (s *Service) evalTrend() *qconsole.EvalTrend { return evalTrend(s) }

// tone 比例 → 卡片色阶（>=hi 绿 / >=mid 默认 / 否则红）。
func tone(ratio, hi, mid float64) string {
	switch {
	case ratio >= hi:
		return "ok"
	case ratio >= mid:
		return ""
	default:
		return "bad"
	}
}

// renderConsolePage 模板渲染入口（qualityConsoleHTML 调用）。
func renderConsolePage(v consoleView) (string, int) {
	var buf bytes.Buffer
	if err := consoleTmpl.Execute(&buf, v); err != nil {
		return "<h1>控制台渲染失败</h1>", http.StatusInternalServerError
	}
	return buf.String(), http.StatusOK
}
