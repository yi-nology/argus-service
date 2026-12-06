// accounting.go —— 历史意见的**处置交代**渲染（从 report.go 拆出）。
//
// 拆文件的理由不是「文件太长」而是**关注点独立**：处置交代说的是「上一轮的意见
// 去哪了」，与报告正文（结论 / 意见清单 / 影响面）不是一回事；两块关注点挤在
// 同一个文件里迟早再撞 max_file_lines 阈值线。
package reportview

import (
	"fmt"
	"strings"
)

// renderFindingAccounting 历史意见的**处置交代**（抑制计数 + 上次审查后增量段）。
//
// **不受 ARGUS_REPORT_META 开关影响**——与 silencedLine 同一纪律（口径见
// report_silenced_test.go）：这两行说的是「上一轮的意见去哪了」，不是元信息。
// ARGUS_REPORT_META 关掉后若连它们一起消失，用户看到的是「漏报」而不是
// 「按设置静默 / 上轮已修复」⇒ G1 增量段藏在元信息开关后面等于没落地
// （v10.0.0 引入本段时落在 renderMeta 里，致 main 门禁红，且
// ARGUS_REPORT_META=false 的部署静默丢交代）。
//
// standard/analyst 两套模板都必须可见：极简模板（minimal）按其「只给结论与
// 高危」的定位不渲染本段，但 standard/analyst 下 Meta=false 仍必须渲染。
func renderFindingAccounting(b *strings.Builder, r Report) {
	if r.Suppressed > 0 {
		fmt.Fprintf(b, "> 另有 %d 条历史意见已被标记为误报，本轮自动抑制。\n", r.Suppressed)
	}
	if r.PriorAddressed > 0 || r.PriorIgnored > 0 || r.PriorPending > 0 {
		parts := make([]string, 0, 3)
		if r.PriorAddressed > 0 {
			parts = append(parts, fmt.Sprintf("%d 条已修复", r.PriorAddressed))
		}
		if r.PriorIgnored > 0 {
			parts = append(parts, fmt.Sprintf("%d 条被忽略", r.PriorIgnored))
		}
		if r.PriorPending > 0 {
			parts = append(parts, fmt.Sprintf("%d 条所在代码已变动、尚未确认修复", r.PriorPending))
		}
		fmt.Fprintf(b, "> 📜 上次审查后：%s。\n", strings.Join(parts, "、"))
	}
}
