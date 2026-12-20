package impactview

import (
	"fmt"
	"strings"
	"testing"

	"github.com/yi-nology/argus/internal/domain"
	"github.com/yi-nology/argus/internal/storage"
)

// TestRenderFallbackHTMLFull 静态降级页全分段/封顶/对比/意见/导航分支。
func TestRenderFallbackHTMLFull(t *testing.T) {
	s := &Snapshot{
		Version: SnapshotVersion,
		Risk:    Risk{Level: RiskHigh, Score: 88, Reasons: []string{"波及 20 个包", "改动含导出符号"}},
		Notes:   []string{"符号层降级：codeintel 未命中"},
	}
	for i := 0; i < 101; i++ {
		f := fmt.Sprintf("pkg/f%03d.go", i)
		s.Changed = append(s.Changed, f)
		s.Nodes = append(s.Nodes,
			Node{ID: "file:" + f, Kind: KindFile, Label: f, Changed: true},
			Node{ID: "file:aff/" + fmt.Sprintf("a%03d.go", i), Kind: KindFile, Label: fmt.Sprintf("a%03d.go", i), Depth: i%3 + 1},
		)
	}
	for i := 0; i < 51; i++ {
		s.FuncDiffs = append(s.FuncDiffs, FuncDiff{File: "pkg/f000.go", Name: fmt.Sprintf("F%d", i), Status: FuncModified})
	}
	opts := ViewOpts{
		NavLink: "/repos/map?owner=o&repo=r",
		Compare: &ImpactCompare{
			PrevTaskID: "t-prev", RiskBefore: Risk{Score: 70}, RiskAfter: Risk{Score: 88},
			PrevNodes: 10, CurNodes: 20, PrevEdges: 5, CurEdges: 9,
			AddedNodes: []Node{{ID: "file:x", Label: "x"}}, RemovedNodes: []Node{{ID: "file:y", Label: "y"}},
		},
		History: map[string]storage.FindingFileHistory{"pkg/f000.go": {Total: 4, Suppressed: 1}},
	}
	for i := 0; i < 51; i++ {
		opts.Findings = append(opts.Findings, domain.Finding{
			File: "pkg/f000.go", Line: i + 1, Severity: "high", Comment: fmt.Sprintf("问题 %d", i),
		})
	}
	page := RenderFallbackHTML(s, "Argus 影响面视图", "任务 t-1", opts)
	for _, want := range []string{
		"<!doctype html>", "prefers-color-scheme:dark", "Argus 影响面视图", "任务 t-1", "风险 🔴 high", "88 分",
		"/repos/map?owner=o&amp;repo=r", "波及 20 个包", "改动含导出符号",
		"对比上一轮", "t-prev", "70→88", "新增波及 1",
		"改动文件（101）", "其余 1 个略", "受影响面（101）",
		"函数级变更（51）", "其余 1 个略", "审查意见（51）",
		"pkg/f000.go:1 [high] 问题 0", "降级/截断注明", "符号层降级",
		"无图形降级视图",
	} {
		if !strings.Contains(page, want) {
			t.Fatalf("fallback 页缺 %q", want)
		}
	}
	// XSS 转义验证
	xss := &Snapshot{
		Risk:    Risk{Level: RiskHigh, Score: 60, Reasons: []string{"<script>alert(1)</script>"}},
		Changed: []string{"a.go"},
		Nodes:   []Node{{ID: "file:a.go", Kind: KindFile, Label: "a.go", Changed: true}},
	}
	xssPage := RenderFallbackHTML(xss, "<img src=x>", "", ViewOpts{NavLink: "/map?a=1&b=2"})
	if strings.Contains(xssPage, "<img src=x>") || strings.Contains(xssPage, "<script>alert(1)</script>") {
		t.Fatalf("fallback 页未正确转义用户输入: %s", xssPage)
	}
	if RenderFallbackHTML(nil, "t", "", ViewOpts{}) != "" {
		t.Fatal("nil 快照应返回空串")
	}
	if RenderFallbackHTML(&Snapshot{}, "t", "", ViewOpts{}) != "" {
		t.Fatal("空节点快照应返回空串")
	}
	// 无对比/无意见/低风险默认徽标分支
	minimal := &Snapshot{Risk: Risk{Level: "", Score: 0},
		Changed: []string{"a.go"},
		Nodes:   []Node{{ID: "file:a.go", Kind: KindFile, Label: "a.go", Changed: true}}}
	p2 := RenderFallbackHTML(minimal, "T", "", ViewOpts{})
	if !strings.Contains(p2, "风险 🟢 low") || strings.Contains(p2, "对比上一轮") {
		t.Fatalf("minimal fallback 异常: %s", p2)
	}
	emptyPage := RenderEmptyRepoHTML("org/repo", []string{"纯文档仓", "<b>注入</b>"})
	if !strings.Contains(emptyPage, "prefers-color-scheme:dark") ||
		!strings.Contains(emptyPage, "org/repo") ||
		strings.Contains(emptyPage, "<b>注入</b>") {
		t.Fatalf("empty repo 页异常: %s", emptyPage)
	}
}
