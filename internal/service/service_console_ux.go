// service_console_ux.go —— 质量控制台易用性增强：时间窗口/仓库筛选/排序/数字格式化。

package service

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/yi-nology/argus/internal/obs"
)

// ConsoleQuery 控制台页面查询参数（GET /console?days=&q=&sort=）。
type ConsoleQuery struct {
	Days  int
	Query string
	Sort  string
}

// normalized 归一化查询参数：days 默认 30 上限 365；q 去空白/封顶 100 字符；
// sort 仅接受 tokens|tasks|commented|rejected，非法值回落 tokens。
func (q ConsoleQuery) normalized() ConsoleQuery {
	if q.Days <= 0 {
		q.Days = 30
	}
	if q.Days > 365 {
		q.Days = 365
	}
	q.Query = strings.TrimSpace(q.Query)
	if rs := []rune(q.Query); len(rs) > 100 {
		q.Query = string(rs[:100])
	}
	switch q.Sort {
	case "tokens", "tasks", "commented", "rejected":
	default:
		q.Sort = "tokens"
	}
	return q
}

// QualityConsoleHTMLFiltered 带查询参数的质量控制台页（read 档）。
func (s *Service) QualityConsoleHTMLFiltered(ctx context.Context, q ConsoleQuery) (string, int) {
	return qualityConsoleHTMLFiltered(s, ctx, q)
}

// qualityConsoleHTMLFiltered 的包级实现。
func qualityConsoleHTMLFiltered(s *Service, ctx context.Context, q ConsoleQuery) (string, int) {
	q = q.normalized()
	stats, st := s.StatsOverview(ctx, "", "", "", q.Days)
	if st != http.StatusOK {
		return "", st
	}
	usage, _ := s.UsageMonthly(ctx)
	v := buildConsoleView(stats, usage, obs.ConsoleMetrics(), s.evalTrend())
	v.Days = q.Days
	v.Query = q.Query
	v.Sort = q.Sort
	v.FixLoopCards = append(v.FixLoopCards, consoleCard{"推送配置", fixPushStatus(s), ""})
	v.RepoTotal = len(v.RepoRows)
	v.RepoRows = filterAndSortConsoleRepos(v.RepoRows, q.Query, q.Sort)
	v.RepoShown = len(v.RepoRows)
	if len(v.RepoRows) == 0 {
		if q.Query != "" {
			v.RepoEmpty = fmt.Sprintf("没有匹配「%s」的仓库", q.Query)
		} else {
			v.RepoEmpty = "窗口内无任务"
		}
	}
	v.Subtitle = fmt.Sprintf("统计窗口 %d 天 · 生成于 %s", q.Days, time.Now().Format("2006-01-02 15:04:05"))
	return renderConsolePage(v)
}

// filterAndSortConsoleRepos 按仓库关键字（platform/owner/repo 子串，忽略大小写）
// 过滤并按指定维度降序排序；同值以仓库坐标升序稳定兜底。
func filterAndSortConsoleRepos(rows []consoleRepoRow, query, sortKey string) []consoleRepoRow {
	needle := strings.ToLower(strings.TrimSpace(query))
	out := make([]consoleRepoRow, 0, len(rows))
	for _, r := range rows {
		key := strings.ToLower(r.Platform + "/" + r.Owner + "/" + r.Repo)
		if needle != "" && !strings.Contains(key, needle) {
			continue
		}
		out = append(out, r)
	}
	metric := func(r consoleRepoRow) int64 {
		switch sortKey {
		case "tasks":
			return r.TasksDone
		case "commented":
			return r.Commented
		case "rejected":
			return r.Rejected
		default:
			return r.Tokens
		}
	}
	slices.SortFunc(out, func(a, b consoleRepoRow) int {
		if c := cmpInt64(metric(a), metric(b)); c != 0 {
			return c
		}
		ka := a.Platform + "/" + a.Owner + "/" + a.Repo
		kb := b.Platform + "/" + b.Owner + "/" + b.Repo
		return strings.Compare(ka, kb)
	})
	return out
}

// fixPushStatus 配置面状态（与“暂无推送记录”的统计面区分，避免误读为未启用）。
func fixPushStatus(s *Service) string {
	if s == nil || s.Cfg == nil || s.Cfg.FixPushMode == "" {
		return "未启用"
	}
	return "已启用（" + s.Cfg.FixPushMode + "）"
}

// formatCompactInt 数字紧凑展示（中文万/亿单位，便于控制台扫读）。
func formatCompactInt(n int64) string {
	abs := n
	if abs < 0 {
		abs = -abs
	}
	switch {
	case abs >= 100_000_000:
		return fmt.Sprintf("%.2f 亿", float64(n)/1e8)
	case abs >= 10_000:
		return fmt.Sprintf("%.1f 万", float64(n)/1e4)
	default:
		return fmt.Sprintf("%d", n)
	}
}

func formatCompactFloat(f float64) string {
	abs := f
	if abs < 0 {
		abs = -abs
	}
	switch {
	case abs >= 100_000_000:
		return fmt.Sprintf("%.2f 亿", f/1e8)
	case abs >= 10_000:
		return fmt.Sprintf("%.1f 万", f/1e4)
	case f == float64(int64(f)):
		return fmt.Sprintf("%d", int64(f))
	default:
		return fmt.Sprintf("%.1f", f)
	}
}

// formatCountAny 把 map[string]any 里的数值统一紧凑格式化。
func formatCountAny(v any) string {
	switch n := v.(type) {
	case int:
		return formatCompactInt(int64(n))
	case int32:
		return formatCompactInt(int64(n))
	case int64:
		return formatCompactInt(n)
	case float64:
		return formatCompactFloat(n)
	default:
		return fmt.Sprintf("%v", v)
	}
}

// formatBudgetAny 月度预算：0 展示为不限额（避免把“未设限”误读成 0 额度）。
func formatBudgetAny(v any) string {
	switch n := v.(type) {
	case int:
		if n == 0 {
			return "不限额"
		}
	case int32:
		if n == 0 {
			return "不限额"
		}
	case int64:
		if n == 0 {
			return "不限额"
		}
	case float64:
		if n == 0 {
			return "不限额"
		}
	}
	return formatCountAny(v)
}
