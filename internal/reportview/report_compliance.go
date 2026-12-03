package reportview

import (
	"fmt"
	"strings"

	"github.com/oagentkit/guardx/fence"
	"github.com/yi-nology/argus/internal/plugin"
)

// renderCompliance 验收清单完成度节（含 scope creep）。
func renderCompliance(b *strings.Builder, r Report) {
	src := r.ReqSource
	if src == "" {
		src = "未关联"
	}
	fmt.Fprintf(b, "（需求源: %s）\n", fence.EscapeUntrusted(src))

	done, total := complianceProgress(r.ACs)
	switch {
	case total == 0:
		b.WriteString("\n\n### 验收清单完成度\n\n**无验收清单（需求模糊或未关联，需人工确认）**\n")
	default:
		icon := "✅"
		if done < total {
			icon = "⚠️"
			for _, ac := range r.ACs {
				if ac.Status == plugin.ACMissing || ac.Status == plugin.ACPartial {
					icon = "⛔"
					break
				}
			}
		}
		fmt.Fprintf(b, "\n\n### 验收清单完成度: %d/%d %s\n", done, total, icon)
		// v5.7.1 运行中断 banner：全灭/大面积中断时收敛为顶部一段说明，
		// AC 行只留短后缀（jianmu MR47 实弹：24-30 行同款长文案刷屏）。
		rtFail := 0
		for _, ac := range r.ACs {
			if plugin.IsRuntimeFailDetail(ac.Evid) {
				rtFail++
			}
		}
		if rtFail > 0 {
			fmt.Fprintf(b, "\n> ⚠️ **本轮 %d/%d 条判定被运行中断**（限流/超时类瞬时故障）：判定作废、非需求不可验证；下方逐条仅留短注，建议错峰重跑任务。\n",
				rtFail, total)
		}
		if done == total {
			// 报告瘦身（2026-12-03）：全部实现时逐条清单与结论行重复占屏，
			// 折叠进 details；未全过保持逐条展开——问题行需要醒目。
			fmt.Fprintf(b, "\n<details>\n<summary>验收清单 %d 条全部实现（点击展开）</summary>\n\n", total)
			for _, ac := range r.ACs {
				detail := ac.Evid
				if detail == "" {
					detail = "—"
				}
				fmt.Fprintf(b, "- %s **%s** %s — %s（%s）\n", ac.Icon(), ac.ID,
					fence.EscapeUntrusted(ac.Text), ac.Status, fence.EscapeUntrusted(detail))
			}
			b.WriteString("\n</details>\n")
		} else {
			for _, ac := range r.ACs {
				detail := ac.Evid
				if detail == "" {
					detail = "—"
				}
				fmt.Fprintf(b, "- %s **%s** %s — %s（%s）\n", ac.Icon(), ac.ID,
					fence.EscapeUntrusted(ac.Text), ac.Status, fence.EscapeUntrusted(detail))
			}
		}
	}

	if len(r.ScopeCreep) > 0 {
		b.WriteString("\n### ⚠️ 需求外改动（scope creep）\n")
		for _, sc := range r.ScopeCreep {
			fmt.Fprintf(b, "- %s: %s\n", fence.EscapeUntrusted(sc.File), fence.EscapeUntrusted(sc.Note))
		}
	}
}

// complianceProgress 统计达成数（implemented 计为达成；partial/missing/unverifiable 不计）。
func complianceProgress(acs []ACCheckView) (done, total int) {
	total = len(acs)
	for _, ac := range acs {
		if ac.Status == plugin.ACImplemented {
			done++
		}
	}
	return done, total
}
