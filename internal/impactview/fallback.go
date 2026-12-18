// fallback.go —— Archify 不可用时的最小静态降级页（v2026-12-18）。
//
// 交互式影响面/代码地图的渲染已统一外包给外部 Archify 渲染器（#226/#230/#238）；
// 本文件只保留无图形能力时的纯 HTML 列表降级（不内嵌 SVG/JS/布局），以及
// 空仓库的诚实空态页。不再维护自研交互地图渲染代码。

package impactview

import (
	"html"
	"strconv"
	"strings"

	"github.com/yi-nology/argus/internal/domain"
	"github.com/yi-nology/argus/internal/storage"
)

// ViewOpts 渲染可选面（Archify IR 导出与静态降级页共用）。
type ViewOpts struct {
	Findings []domain.Finding
	Compare  *ImpactCompare // 同 MR 上一轮快照的集合差(nil=无对比面)
	// History 文件意见历史档案(v5.8.2 惯犯文件热力;key=file 相对路径)
	History map[string]storage.FindingFileHistory
	// RepoMode 仓库地图页模式(v6.1.4):图例措辞切换(「受影响文件/波及」是
	// 影响面语境;地图页节点=包/文件,边=依赖关系词)。
	RepoMode bool
	// NavLink 降级页展示的整仓地图链接（Archify 渲染面不消费）。
	NavLink string
}

// RenderFallbackHTML 无 Archify 渲染器时的静态列表降级页（非交互、零脚本）。
// 快照为空返回空串（调用方转 RenderEmptyRepoHTML 或 404）。
func RenderFallbackHTML(s *Snapshot, title, headLabel string, opts ViewOpts) string {
	if s == nil || len(s.Nodes) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("<!doctype html><html lang=\"zh-CN\"><head><meta charset=\"utf-8\">")
	b.WriteString("<title>" + html.EscapeString(title) + "</title>")
	b.WriteString("<style>body{font:14px/1.6 -apple-system,\"PingFang SC\",\"Microsoft YaHei\",sans-serif;max-width:960px;margin:32px auto;padding:0 20px;color:#0f172a;background:#f8fafc}h1{font-size:20px}h2{font-size:15px;margin:18px 0 6px}ul{color:#334155;line-height:1.7;padding-left:22px}.meta{color:#64748b;font-size:12px}.box{background:#fff;border:1px solid #e2e8f0;border-radius:8px;padding:16px 20px}</style></head><body>")
	b.WriteString("<div class=\"box\"><h1>" + html.EscapeString(title))
	if headLabel != "" {
		b.WriteString(" <span class=\"meta\">" + html.EscapeString(headLabel) + "</span>")
	}
	b.WriteString("</h1>")
	b.WriteString("<p class=\"meta\">风险 " + html.EscapeString(riskBadge(s.Risk.Level)) +
		" · " + strconv.Itoa(s.Risk.Score) + " 分 · 改动 " + strconv.Itoa(len(s.Changed)) +
		" · 节点 " + strconv.Itoa(len(s.Nodes)) + " · 边 " + strconv.Itoa(len(s.Edges)) + "</p>")
	if opts.NavLink != "" {
		b.WriteString("<p><a href=\"" + html.EscapeString(opts.NavLink) + "\">🗺 整仓地图</a></p>")
	}
	if len(s.Risk.Reasons) > 0 {
		b.WriteString("<ul>")
		for _, r := range s.Risk.Reasons {
			b.WriteString("<li>" + html.EscapeString(r) + "</li>")
		}
		b.WriteString("</ul>")
	}
	if cmp := opts.Compare; cmp != nil {
		b.WriteString("<p><b>对比上一轮</b>（" + html.EscapeString(cmp.PrevTaskID) + "）：风险 " +
			strconv.Itoa(cmp.RiskBefore.Score) + "→" + strconv.Itoa(cmp.RiskAfter.Score) +
			" · 节点 " + strconv.Itoa(cmp.PrevNodes) + "→" + strconv.Itoa(cmp.CurNodes) +
			" · 边 " + strconv.Itoa(cmp.PrevEdges) + "→" + strconv.Itoa(cmp.CurEdges) +
			"（新增波及 " + strconv.Itoa(len(cmp.AddedNodes)) + "，移除 " + strconv.Itoa(len(cmp.RemovedNodes)) + "）</p>")
	}
	if len(s.Changed) > 0 {
		b.WriteString("<h2>改动文件（" + strconv.Itoa(len(s.Changed)) + "）</h2><ul>")
		for i, f := range s.Changed {
			if i >= 100 {
				b.WriteString("<li>…（其余 " + strconv.Itoa(len(s.Changed)-i) + " 个略）</li>")
				break
			}
			b.WriteString("<li>" + html.EscapeString(f) + "</li>")
		}
		b.WriteString("</ul>")
	}
	affected := make([]Node, 0)
	for _, n := range s.Nodes {
		if !n.Changed {
			affected = append(affected, n)
		}
	}
	if len(affected) > 0 {
		b.WriteString("<h2>受影响面（" + strconv.Itoa(len(affected)) + "）</h2><ul>")
		for i, n := range affected {
			if i >= 100 {
				b.WriteString("<li>…（其余 " + strconv.Itoa(len(affected)-i) + " 个略）</li>")
				break
			}
			line := n.Kind + " " + n.Label
			if n.Depth > 0 {
				line += " · 深度 " + strconv.Itoa(n.Depth)
			}
			b.WriteString("<li>" + html.EscapeString(line) + "</li>")
		}
		b.WriteString("</ul>")
	}
	if len(s.FuncDiffs) > 0 {
		b.WriteString("<h2>函数级变更（" + strconv.Itoa(len(s.FuncDiffs)) + "）</h2><ul>")
		for i, fd := range s.FuncDiffs {
			if i >= 50 {
				b.WriteString("<li>…（其余 " + strconv.Itoa(len(s.FuncDiffs)-i) + " 个略）</li>")
				break
			}
			b.WriteString("<li>" + html.EscapeString(fd.Status+" "+fd.Name+" · "+fd.File) + "</li>")
		}
		b.WriteString("</ul>")
	}
	if len(opts.Findings) > 0 {
		b.WriteString("<h2>审查意见（" + strconv.Itoa(len(opts.Findings)) + "）</h2><ul>")
		for i, f := range opts.Findings {
			if i >= 50 {
				b.WriteString("<li>…（其余 " + strconv.Itoa(len(opts.Findings)-i) + " 个略）</li>")
				break
			}
			loc := f.File
			if f.Line > 0 {
				loc += ":" + strconv.Itoa(f.Line)
			}
			b.WriteString("<li>" + html.EscapeString(loc+" ["+f.Severity+"] "+f.Comment) + "</li>")
		}
		b.WriteString("</ul>")
	}
	if len(s.Notes) > 0 {
		b.WriteString("<h2>降级/截断注明</h2><ul>")
		for _, n := range s.Notes {
			b.WriteString("<li>" + html.EscapeString(n) + "</li>")
		}
		b.WriteString("</ul>")
	}
	b.WriteString("<p class=\"meta\">交互式图谱由外部 Archify 渲染器生成；当前为无图形降级视图（ARGUS_ARCHIFY_URL 未配置或渲染失败）。</p>")
	b.WriteString("</div></body></html>")
	return b.String()
}

// RenderEmptyRepoHTML 纯文档仓/无可解析代码节点时的诚实空态页（P1-1）：
// 供 HTTP 入口返回 200 说明原因，避免把「纯文档仓」错报为 502 网关故障。
func RenderEmptyRepoHTML(repoLabel string, notes []string) string {
	var b strings.Builder
	b.WriteString("<!doctype html><html lang=\"zh-CN\"><head><meta charset=\"utf-8\"><title>Argus 仓库代码地图</title>")
	b.WriteString("<style>body{font-family:system-ui,-apple-system,sans-serif;max-width:720px;margin:48px auto;padding:0 20px;color:#1f2937}h1{font-size:20px}ul{color:#4b5563;line-height:1.7}.box{border:1px solid #e5e7eb;border-radius:8px;padding:20px;background:#f9fafb}</style></head><body>")
	b.WriteString("<div class=\"box\"><h1>Argus 仓库代码地图 · ")
	b.WriteString(html.EscapeString(repoLabel))
	b.WriteString("</h1><p>当前仓库未扫描到可视化的代码模块或依赖边（例如纯文档仓库）。</p>")
	if len(notes) > 0 {
		b.WriteString("<ul>")
		for _, n := range notes {
			b.WriteString("<li>" + html.EscapeString(n) + "</li>")
		}
		b.WriteString("</ul>")
	}
	b.WriteString("</div></body></html>")
	return b.String()
}
