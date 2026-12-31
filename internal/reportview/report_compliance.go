package reportview

import (
	"fmt"
	"strings"

	"github.com/oagentkit/guardx/fence"
	"github.com/yi-nology/argus/internal/plugin"
)

// renderComplianceSource 续写标题行尾的「（需求源: …）」并换行（保持标题相邻契约）。
func renderComplianceSource(b *strings.Builder, r Report) {
	src := r.ReqSource
	if src == "" {
		src = "未关联"
	}
	fmt.Fprintf(b, "（需求源: %s）\n", fence.EscapeUntrusted(src))
}

// renderCompliance 验收清单完成度节（含 scope creep）。
// 报告瘦身 2.0：仅展开未达标项（❌/⚠️/❓），已实现项（✅）自动折叠进 details；
// 需求外改动（scope creep）同样折叠进 details，不把主屏挤到下方。
func renderCompliance(b *strings.Builder, r Report) {
	done, total := complianceProgress(r.ACs)
	switch {
	case total == 0:
		b.WriteString("\n### 验收清单完成度\n\n**无验收清单（需求模糊或未关联，需人工确认）**\n")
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
		fmt.Fprintf(b, "\n### 验收清单完成度: %d/%d %s\n", done, total, icon)
		// v5.7.1 运行中断 banner：全灭/大面积中断时收敛为顶部一段说明，
		// AC 行只留短后缀（jianmu MR47 实弹：24-30 行同款长文案刷屏）。
		rtFail := 0
		for _, ac := range r.ACs {
			if plugin.IsRuntimeFailDetail(ac.Evid) || plugin.IsRuntimeFailDetail(ac.Note) {
				rtFail++
			}
		}
		if rtFail > 0 {
			fmt.Fprintf(b, "\n> ⚠️ **本轮 %d/%d 条判定被运行中断**（限流/超时类瞬时故障）：判定作废、非需求不可验证；下方逐条仅留短注，建议错峰重跑任务。\n",
				rtFail, total)
		}
		switch {
		case done == total:
			fmt.Fprintf(b, "\n<details>\n<summary>验收清单 %d 条全部实现（点击展开）</summary>\n\n", total)
			writeACLines(b, r.ACs)
			b.WriteString("\n</details>\n")
		case done > 0:
			var pending, passed []ACCheckView
			for _, ac := range r.ACs {
				if ac.Status == plugin.ACImplemented {
					passed = append(passed, ac)
				} else {
					pending = append(pending, ac)
				}
			}
			writeACLines(b, pending)
			fmt.Fprintf(b, "\n<details>\n<summary>已实现 %d 条（点击展开）</summary>\n\n", len(passed))
			writeACLines(b, passed)
			b.WriteString("\n</details>\n")
		default:
			writeACLines(b, r.ACs)
		}
	}

	if len(r.ScopeCreep) > 0 {
		fmt.Fprintf(b, "\n<details>\n<summary>⚠️ 需求外改动（%d 处，供参考）</summary>\n\n", len(r.ScopeCreep))
		for _, sc := range r.ScopeCreep {
			fmt.Fprintf(b, "- %s: %s\n", fence.EscapeUntrusted(sc.File), fence.EscapeUntrusted(sc.Note))
		}
		b.WriteString("\n</details>\n")
	}
}

func writeACLines(b *strings.Builder, acs []ACCheckView) {
	for _, ac := range acs {
		detail := ac.Evid
		if detail == "" {
			detail = "—"
		}
		fmt.Fprintf(b, "- %s **%s** %s — %s（%s）", ac.Icon(), fence.EscapeUntrusted(ac.ID),
			fence.EscapeUntrusted(ac.Text), fence.EscapeUntrusted(ac.Status), fence.EscapeUntrusted(detail))
		// 降级/未达标原因与证据同显：否则用户看到“证据齐全”却 unverifiable 无从理解。
		if note := strings.TrimSpace(ac.Note); note != "" &&
			ac.Status != plugin.ACImplemented &&
			note != strings.TrimSpace(detail) &&
			!strings.Contains(detail, note) {
			fmt.Fprintf(b, " — 说明：%s", fence.EscapeUntrusted(clipRunes(note, 300)))
		}
		b.WriteString("\n")
	}
}

// clipRunes 按 rune 截断长说明（保留 UTF-8 边界）。
func clipRunes(s string, max int) string {
	rs := []rune(s)
	if len(rs) <= max {
		return s
	}
	return string(rs[:max]) + "…"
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
