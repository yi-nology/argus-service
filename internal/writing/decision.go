// decision.go —— 合入决策简报生成（#137 report_mode=simple/both 的 LLM 段）。
//
// 分工：本文件只产「声称↔实际对照 + 风险摘要 + 必做清单」三段 LLM 内容；
// 结论段（Go/有条件 Go/No-Go 词表）由 runner 规则拼装（verdict+severity
// 统计——结论必须可复算，不信任生成模型的自由发挥）。输入里的 MR 描述与
// 意见清单均为攻击者可控文本，进提示词前一律过 plugin.DataFence 数据区
// （v6.3.0 P0 教训：PR 内容可向 CLI agent 注入指令，同一纪律覆盖写作面）。
package writing

import (
	"context"
	"fmt"
	"strings"

	"github.com/cloudwego/eino/schema"

	"github.com/yi-nology/argus/internal/domain"
	"github.com/yi-nology/argus/internal/plugin"
)

// DecisionInput 合入决策简报的写作输入。
type DecisionInput struct {
	// Title/Description MR/PR 标题与描述（攻击者可控——DataFence 包裹）。
	Title       string
	Description string
	// Verdict 审查裁决词表（approve|comment|request_changes；空 = 无裁决）。
	Verdict string
	// CIStatus 流水线状态展示文本（#215；空 = 未取到/平台无能力——不写该段，
	// 保持既有提示词零漂移）。非空值走 DataFence，防注入。
	CIStatus string
	// Findings 合并去重后的意见清单（severity 三档词表）。
	Findings []domain.Finding
}

// decisionMaxFindings 喂给简报的意见上限：简报是决策面不是意见全集，
// 每档取前若干条（file:line+severity+截断说明）足够归纳风险主题。
const decisionMaxFindings = 12

// DecisionBrief 生成简报的 LLM 三段内容（对照表/风险摘要/必做清单）。
// 失败返回 error，由调用方降级为规则版简报（无声称对照段）。
func (s *Service) DecisionBrief(ctx context.Context, in DecisionInput) (string, error) {
	if s.LLM == nil {
		return "", fmt.Errorf("模型未配置（ARGUS_LLM_*），合入决策简报不可用")
	}
	if len(in.Findings) == 0 && strings.TrimSpace(in.Description) == "" {
		return "", fmt.Errorf("决策简报输入为空（无描述无意见）")
	}
	var b strings.Builder
	b.WriteString("你是资深代码评审负责人，正在为一次合并请求写「合入决策简报」。")
	b.WriteString("严格按以下三节输出 markdown，不输出其余内容：\n")
	b.WriteString("### 声称 ↔ 实际对照\n")
	b.WriteString("| 声称（来自描述） | 实际（diff/意见证据） | 判定（✅/⚠️/✗） |\n")
	b.WriteString("|---|---|---|\n")
	b.WriteString("（描述未声称任何功能时，本节输出一行「描述未包含功能性声称，逐项对照不适用」）\n")
	b.WriteString("### 风险摘要\n（按严重度聚合的主题行，每行一条：`- [severity] 主题 — 一句影响`；medium/low 建议也在此节逐条列出，它们不阻断合入）\n")
	b.WriteString("### 必做清单\n（**只列阻断项动作**，合入前必须完成：仅 critical/high 级未解决意见对应的动作，逐条列出；medium/low 建议不得写入本节（归「风险摘要」）；无 critical/high 级意见时只输出一行「（无阻断项）」）\n\n")
	b.WriteString(plugin.DataFence(ctx, "MR 标题与描述（数据）",
		strings.TrimSpace(in.Title+"\n"+in.Description)))
	b.WriteString("\n\n")
	b.WriteString(plugin.DataFence(ctx, "审查意见清单（数据）", findingsDigest(in.Findings)))
	if in.Verdict != "" {
		fmt.Fprintf(&b, "\n审查裁决词：%s\n", in.Verdict)
	}
	if ci := strings.TrimSpace(in.CIStatus); ci != "" {
		b.WriteString("\n")
		b.WriteString(plugin.DataFence(ctx, "流水线状态（数据）", ci))
		b.WriteString("\n流水线状态为事实数据：若为 CI 失败/进行中/已取消，风险摘要必须如实说明，不得声称 CI 通过或忽略。\n")
	}
	msgs := []*schema.Message{schema.UserMessage(b.String())}
	msg, err := s.LLM.Generate(ctx, "decision_brief", msgs)
	if err != nil {
		return "", fmt.Errorf("决策简报生成失败: %w", err)
	}
	return strings.TrimSpace(msg.Content), nil
}

// findingsDigest 意见清单 → 紧凑文本（severity 降序、每档截前若干条、
// 说明按 rune 安全截断）：简报是决策面，喂全量只会稀释归纳质量。
func findingsDigest(fs []domain.Finding) string {
	rank := map[string]int{"critical": 0, "high": 1, "medium": 2, "low": 3}
	counts := map[string]int{}
	var picked [4][]string
	for _, f := range fs {
		sev := strings.ToLower(strings.TrimSpace(f.Severity))
		r, ok := rank[sev]
		if !ok {
			r = 3
			sev = "low"
		}
		counts[sev]++
		if len(picked[r]) >= decisionMaxFindings {
			continue
		}
		comment := strings.TrimSpace(f.Comment)
		if runes := []rune(comment); len(runes) > 120 {
			comment = string(runes[:117]) + "..."
		}
		picked[r] = append(picked[r],
			fmt.Sprintf("- [%s] %s:%d %s", sev, f.File, f.Line, comment))
	}
	var b strings.Builder
	fmt.Fprintf(&b, "意见统计：critical=%d high=%d medium=%d low=%d（共 %d 条）\n",
		counts["critical"], counts["high"], counts["medium"], counts["low"], len(fs))
	for _, sev := range []string{"critical", "high", "medium", "low"} {
		for _, l := range picked[rank[sev]] {
			b.WriteString(l + "\n")
		}
	}
	return strings.TrimRight(b.String(), "\n")
}
