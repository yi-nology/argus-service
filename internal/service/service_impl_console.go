// service_impl_console.go —— Service 方法体的包级实现（转发壳见原文件）。

package service

import (
	"context"

	"github.com/yi-nology/argus/internal/qconsole"
)

// qualityConsoleHTML 的包级实现（转发壳见原文件）：默认 30 天控制台。
func qualityConsoleHTML(s *Service, ctx context.Context) (string, int) {
	return qualityConsoleHTMLFiltered(s, ctx, ConsoleQuery{})
}

// evalTrend 的包级实现（转发壳见原文件）。
func evalTrend(s *Service) *qconsole.EvalTrend {
	path := "eval/results/baseline-latest.json"
	if s.Cfg != nil && s.Cfg.EvalReportPath != "" {
		path = s.Cfg.EvalReportPath
	}
	return qconsole.LoadEvalTrend(path)
}
