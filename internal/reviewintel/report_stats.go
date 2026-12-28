package reviewintel

import (
	"encoding/json"
	"fmt"
	"os"
)

// LoadReport 读取 benchmark 报告 JSON（用于离线统计/指标/路由消费）。
func LoadReport(path string) (*Report, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("reviewintel: 读报告 %s: %w", path, err)
	}
	var rep Report
	if err := json.Unmarshal(raw, &rep); err != nil {
		return nil, fmt.Errorf("reviewintel: 解析报告 %s: %w", path, err)
	}
	return &rep, nil
}

// StatsFromReportFile 读报告并转路由统计；文件缺失/损坏返回 nil（调用方按无历史回落）。
func StatsFromReportFile(path string) []Stats {
	if path == "" {
		return nil
	}
	rep, err := LoadReport(path)
	if err != nil {
		return nil
	}
	return StatsFromReport(rep)
}
