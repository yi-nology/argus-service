// service_impl_console.go —— Service 方法体的包级实现（转发壳见原文件）。

package service

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/yi-nology/argus/internal/obs"
	"github.com/yi-nology/argus/internal/qconsole"
)

// qualityConsoleHTML 的包级实现（转发壳见原文件）。
func qualityConsoleHTML(s *Service, ctx context.Context) (string, int) {
	stats, st := s.StatsOverview(ctx, "", "", "", 30)
	if st != http.StatusOK {
		return "", st
	}
	usage, _ := s.UsageMonthly(ctx) // 失败降级为空块（控制台不因用量面故障 500）
	metrics := obs.ConsoleMetrics()

	v := buildConsoleView(stats, usage, metrics, s.evalTrend())
	v.Subtitle = fmt.Sprintf(
		"窗口 %v 天 · 生成于 %s · 数据来自 /stats /usage /metrics 既有聚合面（零新表）",
		stats["window_days"], time.Now().Format("2006-01-02 15:04:05"))
	return renderConsolePage(v)
}

// evalTrend 的包级实现（转发壳见原文件）。
func evalTrend(s *Service) *qconsole.EvalTrend {
	path := "eval/results/baseline-latest.json"
	if s.Cfg != nil && s.Cfg.EvalReportPath != "" {
		path = s.Cfg.EvalReportPath
	}
	return qconsole.LoadEvalTrend(path)
}
