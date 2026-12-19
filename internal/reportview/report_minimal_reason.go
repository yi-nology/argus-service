// report_minimal_reason.go —— 极简模板的原因摘要（避免只给结论不给依据）。

package reportview

import (
	"fmt"
	"strings"

	"github.com/yi-nology/argus/internal/plugin"
)

// minimalReasonLines 生成极简模板的「原因摘要」：只列可行动的事实（未达标 AC、
// 待确认 AC、scope creep 文件、中低危计数、完备性首项），不展开中低危全文。
func minimalReasonLines(r Report) []string {
	var lines []string
	switch r.Rule {
	case "R5.1":
		var bad []string
		for _, ac := range r.ACs {
			if ac.Status == plugin.ACMissing || ac.Status == plugin.ACPartial {
				bad = append(bad, fmt.Sprintf("%s（%s）", ac.ID, ac.Status))
			}
		}
		if len(bad) > 0 {
			lines = append(lines, "未达标验收项："+minimalJoin(bad, 6))
		} else {
			lines = append(lines, "存在未达标验收项，详见任务详情")
		}
	case "R5.3":
		if r.ShowCompliance && len(r.ACs) == 0 {
			lines = append(lines, "缺少可判定的验收清单（需求模糊或未关联需求）")
		}
		var unv []string
		for _, ac := range r.ACs {
			if ac.Status == plugin.ACUnverifiable {
				unv = append(unv, ac.ID)
			}
		}
		if len(unv) > 0 {
			lines = append(lines, fmt.Sprintf("待确认验收项 %d 条：%s", len(unv), minimalJoin(unv, 6)))
		}
		if len(r.ScopeCreep) > 0 {
			files := make([]string, 0, len(r.ScopeCreep))
			for _, sc := range r.ScopeCreep {
				if f := strings.TrimSpace(sc.File); f != "" {
					files = append(files, f)
				}
			}
			if len(files) > 0 {
				lines = append(lines, fmt.Sprintf("需求外改动 %d 处：%s", len(r.ScopeCreep), minimalJoin(files, 4)))
			} else {
				lines = append(lines, fmt.Sprintf("需求外改动 %d 处", len(r.ScopeCreep)))
			}
		}
		if len(r.Completeness) > 0 {
			lines = append(lines, "审查覆盖不完整："+minimalClip(r.Completeness[0], 120))
		}
		if len(lines) == 0 {
			lines = append(lines, "需人工确认（详见任务详情）")
		}
	case "R5.4":
		medium, low := 0, 0
		for _, f := range r.Findings {
			switch f.Severity {
			case plugin.SeverityMedium:
				medium++
			case plugin.SeverityLow:
				low++
			}
		}
		if medium+low > 0 {
			lines = append(lines, fmt.Sprintf("中低危意见：medium %d 条、low %d 条（极简模板未展开）", medium, low))
		} else {
			lines = append(lines, "存在中低危意见（极简模板未展开，详见任务详情）")
		}
	case "R5.C":
		if len(r.Completeness) > 0 {
			lines = append(lines, "审查覆盖不完整："+minimalClip(r.Completeness[0], 120))
		} else {
			lines = append(lines, "审查覆盖不完整（详见任务详情）")
		}
	}
	return lines
}

func minimalJoin(items []string, max int) string {
	if len(items) <= max {
		return strings.Join(items, "、")
	}
	return strings.Join(items[:max], "、") + fmt.Sprintf(" 等 %d 项", len(items))
}

func minimalClip(s string, max int) string {
	rs := []rune(strings.TrimSpace(s))
	if len(rs) <= max {
		return string(rs)
	}
	return string(rs[:max]) + "…"
}
