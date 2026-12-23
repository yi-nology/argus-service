package archanalysis

// render.go —— 确定性结构事实 section 渲染（整体经 plugin.DataFence 数据区围栏）。

import (
	"context"
	"fmt"
	"strings"

	"github.com/oekit/pkg/stringx"

	"github.com/yi-nology/argus/internal/plugin"
)

// Render 把结果渲染为确定性结构事实 section（内容整体经 plugin.DataFence 包裹，
// 诊断文本里的伪造围栏边界会被中和）。
func Render(ctx context.Context, res Result) string {
	if len(res.Languages) == 0 {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "架构静态诊断（Archify code-analysis 增量事实）：语言=%s；扫描文件=%d；verdict=%s；error=%d warning=%d info=%d；优先提示 %d 条（上限 %d）\n",
		strings.Join(res.Languages, ","), res.Files, res.Verdict,
		res.ErrorCount, res.WarningCount, res.InfoCount, len(res.Findings), maxFindings)
	for _, f := range res.Findings {
		loc := f.File
		if loc == "" && len(f.Files) > 0 {
			loc = strings.Join(f.Files, ", ")
		} else if loc != "" && len(f.Files) > 1 {
			loc = fmt.Sprintf("%s (+%d files)", loc, len(f.Files)-1)
		}
		if f.Line > 0 {
			loc = fmt.Sprintf("%s:%d", loc, f.Line)
		}
		if loc == "" {
			loc = "-"
		}
		fmt.Fprintf(&b, "- [%s] %s %s: %s\n", f.Severity, f.Code, loc, truncateRunes(f.Message, maxMessageRunes))
	}
	return plugin.DataFence(ctx, "架构静态诊断（Archify code-analysis，数据）", strings.TrimRight(b.String(), "\n"))
}

func truncateRunes(s string, max int) string {
	out, truncated := stringx.TruncRunes(s, max)
	if !truncated {
		return s
	}
	return out + "…"
}
