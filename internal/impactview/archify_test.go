// archify_test.go —— Snapshot→Archify IR 适配器单测（#230）：结构/确定性/
// compare/findings/history/funcdiff 映射与 ID 清洗碰撞。

package impactview

import (
	"encoding/json"
	"regexp"
	"strings"
	"testing"

	"github.com/yi-nology/argus/internal/domain"
	"github.com/yi-nology/argus/internal/storage"
)

var archifyIDRe = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_-]*$`)

func archifyFixture() *Snapshot {
	return &Snapshot{
		Version: SnapshotVersion,
		Risk:    Risk{Level: RiskHigh, Score: 78, Reasons: []string{"改动影响 3 个包", "对外暴露面"}},
		Changed: []string{"internal/a/a.go"},
		Nodes: []Node{
			{ID: "file:internal/a/a.go", Kind: KindFile, Label: "a.go", Changed: true, Detail: "a.go:10"},
			{ID: "pkg:internal/b", Kind: KindPackage, Label: "internal/b", Depth: 1},
			{ID: "test:internal/b/b_test.go", Kind: KindTest, Label: "b_test.go", Depth: 1},
			{ID: "sym:internal/a/a.go:Run", Kind: KindSymbol, Label: "Run", Depth: 1},
			{ID: "resource:deploy/svc.yaml#Service", Kind: KindResource, Label: "svc", Depth: 2},
		},
		Edges: []Edge{
			{From: "file:internal/a/a.go", To: "pkg:internal/b", Rel: RelImport},
			{From: "pkg:internal/b", To: "test:internal/b/b_test.go", Rel: RelTestOf},
			{From: "file:internal/a/a.go", To: "resource:deploy/svc.yaml#Service", Rel: RelDrift},
			{From: "file:internal/a/a.go", To: "file:internal/a/a.go", Rel: RelCouple},
			{From: "file:internal/a/a.go", To: "file:missing.go", Rel: RelCaller},
		},
		Packages: []PkgImpact{{Path: "internal/b", Files: 4, Tests: 2, Exposed: true, Depth: 1}},
		Coupling: []Couple{{File: "internal/a/a.go", Other: "internal/b/b.go", Count: 4}},
		FuncDiffs: []FuncDiff{
			{File: "internal/a/a.go", Name: "Run", Status: FuncModified, SigSame: true},
			{File: "internal/a/a.go", Name: "New", Status: FuncAdded},
		},
		Stats: Stats{GoFiles: 10, Packages: 3, TookMS: 12},
		Stack: []string{"go", "yaml"},
		Notes: []string{"符号层降级：codeintel 未命中"},
	}
}

func archifyCompByLabel(t *testing.T, ir *ArchifyIR, label string) ArchifyComponent {
	t.Helper()
	for _, c := range ir.Components {
		if c.Label == label {
			return c
		}
	}
	t.Fatalf("未找到 label=%q 的组件", label)
	return ArchifyComponent{}
}

func archifyCardByTitle(ir *ArchifyIR, title string) *ArchifyCard {
	for i := range ir.Cards {
		if ir.Cards[i].Title == title {
			return &ir.Cards[i]
		}
	}
	return nil
}

func TestBuildArchifyIRBasics(t *testing.T) {
	s := archifyFixture()
	ir, err := BuildArchifyIR(s, ViewOpts{})
	if err != nil {
		t.Fatalf("BuildArchifyIR: %v", err)
	}
	if ir.SchemaVersion != 1 || ir.DiagramType != "architecture" || ir.Layout.Mode != "auto" {
		t.Fatalf("schema 头错误: %+v", ir)
	}
	if ir.Meta.Title != archifyTitleImpact || ir.Meta.Output != archifyOutputImpact || ir.Meta.Locale != "zh-CN" {
		t.Fatalf("meta 错误: %+v", ir.Meta)
	}
	if !strings.Contains(ir.Meta.Subtitle, "high（78 分）") {
		t.Fatalf("subtitle 缺风险分: %q", ir.Meta.Subtitle)
	}
	if len(ir.Components) != 5 {
		t.Fatalf("组件数 %d != 5", len(ir.Components))
	}
	seen := map[string]bool{}
	for i, c := range ir.Components {
		if !archifyIDRe.MatchString(c.ID) {
			t.Errorf("组件 ID 非法: %q", c.ID)
		}
		if seen[c.ID] {
			t.Errorf("组件 ID 重复: %q", c.ID)
		}
		seen[c.ID] = true
		if i > 0 && ir.Components[i-1].ID > c.ID {
			t.Errorf("组件未按 ID 排序: %s > %s", ir.Components[i-1].ID, c.ID)
		}
	}
	file := archifyCompByLabel(t, ir, "a.go")
	if file.Type != "backend" || file.Change != "modified" || !file.Emphasis {
		t.Errorf("file 组件映射错误: %+v", file)
	}
	if !strings.Contains(file.Sublabel, "改动源") || file.Tag != KindFile {
		t.Errorf("file sublabel/tag 错误: %+v", file)
	}
	pkg := archifyCompByLabel(t, ir, "internal/b")
	if !strings.Contains(pkg.Explanation, "包：4 文件 / 2 测试 / 暴露=true / 深度=1") {
		t.Errorf("pkg 说明缺包聚合: %q", pkg.Explanation)
	}
	if got := archifyCompByLabel(t, ir, "b_test.go").Type; got != "external" {
		t.Errorf("test 组件 type=%q 应为 external", got)
	}
	if got := archifyCompByLabel(t, ir, "svc").Type; got != "cloud" {
		t.Errorf("resource 组件 type=%q 应为 cloud", got)
	}
	if len(ir.Connections) != 3 {
		t.Fatalf("连接数 %d != 3（自环与悬空边应剔除）: %+v", len(ir.Connections), ir.Connections)
	}
	variants := map[string]string{}
	for _, c := range ir.Connections {
		variants[c.Label] = c.Variant
		if !seen[c.From] || !seen[c.To] {
			t.Errorf("连接引用了不存在的组件: %+v", c)
		}
	}
	if variants[RelTestOf] != "dashed" || variants[RelDrift] != "security" || variants[RelImport] != "" {
		t.Errorf("边样式映射错误: %+v", variants)
	}
	if len(ir.Boundaries) != 1 || ir.Boundaries[0].Kind != "region" ||
		len(ir.Boundaries[0].Wraps) != 1 || ir.Boundaries[0].Wraps[0] != file.ID {
		t.Errorf("改动源边界错误: %+v", ir.Boundaries)
	}
	risk := archifyCardByTitle(ir, "风险评分")
	if risk == nil || risk.Dot != "rose" || len(risk.Items) != 3 || risk.Items[0] != "level=high score=78" {
		t.Errorf("风险卡错误: %+v", risk)
	}
	if archifyCardByTitle(ir, "与上一轮对比") != nil || archifyCardByTitle(ir, "审查意见（3）") != nil {
		t.Errorf("无 compare/findings 时不应生成对应卡片")
	}
	fdCard := archifyCardByTitle(ir, "函数级变更（2）")
	if fdCard == nil || len(fdCard.Items) != 2 || !strings.Contains(fdCard.Items[0], "modified Run") {
		t.Errorf("函数级变更卡错误: %+v", fdCard)
	}
	if archifyCardByTitle(ir, "历史共变 Top") == nil || archifyCardByTitle(ir, "技术栈画像") == nil ||
		archifyCardByTitle(ir, "降级/截断注明") == nil {
		t.Errorf("缺少共变/技术栈/降级卡片: %+v", ir.Cards)
	}
	if !strings.Contains(file.Explanation, "函数级变更 2 条：modified Run、added New") {
		t.Errorf("file 说明缺函数 diff: %q", file.Explanation)
	}
}

func TestBuildArchifyIRViewOpts(t *testing.T) {
	s := archifyFixture()
	cmp := &ImpactCompare{
		PrevTaskID:   "task-prev",
		RiskBefore:   Risk{Level: RiskMedium, Score: 60},
		RiskAfter:    s.Risk,
		AddedNodes:   []Node{{ID: "test:internal/b/b_test.go", Kind: KindTest, Label: "b_test.go"}},
		RemovedNodes: []Node{{ID: "pkg:internal/old", Kind: KindPackage, Label: "internal/old", Depth: 2}},
		AddedEdges:   []Edge{{From: "file:internal/a/a.go", To: "pkg:internal/b", Rel: RelImport}},
		RemovedEdges: []Edge{{From: "file:internal/a/a.go", To: "pkg:internal/old", Rel: RelImport}},
		PrevNodes:    4, CurNodes: 5, PrevEdges: 2, CurEdges: 3,
	}
	opts := ViewOpts{
		Compare: cmp,
		Findings: []domain.Finding{
			{File: "internal/a/a.go", Line: 12, Severity: "high", Comment: "空指针风险\n需要判空"},
			{File: "internal/a/a.go", Line: 3, Severity: "medium", Comment: "命名"},
			{File: "other.go", Line: 1, Severity: "low", Comment: "孤立意见"},
		},
		History: map[string]storage.FindingFileHistory{
			"internal/a/a.go": {Total: 5, Suppressed: 1},
		},
	}
	ir, err := BuildArchifyIR(s, opts)
	if err != nil {
		t.Fatalf("BuildArchifyIR: %v", err)
	}
	testComp := archifyCompByLabel(t, ir, "b_test.go")
	if testComp.Change != "added" || !testComp.Emphasis {
		t.Errorf("新增节点 change/emphasis 错误: %+v", testComp)
	}
	ghost := archifyCompByLabel(t, ir, "internal/old")
	if ghost.Change != "removed" || ghost.Emphasis {
		t.Errorf("消失节点 ghost 错误: %+v", ghost)
	}
	var addedConn, removedConn *ArchifyConnection
	for i := range ir.Connections {
		c := &ir.Connections[i]
		if c.To == ghost.ID {
			removedConn = c
		}
		if c.From == archifyCompByLabel(t, ir, "a.go").ID && c.To == archifyCompByLabel(t, ir, "internal/b").ID {
			addedConn = c
		}
	}
	if addedConn == nil || addedConn.Change != "added" {
		t.Errorf("新增边 change 错误: %+v", addedConn)
	}
	if removedConn == nil || removedConn.Change != "removed" {
		t.Errorf("消失边 change 错误: %+v", removedConn)
	}
	file := archifyCompByLabel(t, ir, "a.go")
	for _, want := range []string{
		"函数级变更 2 条", "历史意见 5 次（人工抑制 1）", "审查意见 2 条",
		"internal/a/a.go:3 [medium] 命名", "internal/a/a.go:12 [high] 空指针风险 需要判空",
	} {
		if !strings.Contains(file.Explanation, want) {
			t.Errorf("file 说明缺 %q: %q", want, file.Explanation)
		}
	}
	cmpCard := archifyCardByTitle(ir, "与上一轮对比")
	if cmpCard == nil || !strings.Contains(strings.Join(cmpCard.Items, "\n"), "风险分 60→78（Δ+18）") ||
		!strings.Contains(strings.Join(cmpCard.Items, "\n"), "上一轮任务 task-prev") {
		t.Errorf("对比卡错误: %+v", cmpCard)
	}
	findCard := archifyCardByTitle(ir, "审查意见（3）")
	if findCard == nil || !strings.Contains(strings.Join(findCard.Items, "\n"), "other.go:1 [low] 孤立意见") {
		t.Errorf("意见卡错误: %+v", findCard)
	}
	histCard := archifyCardByTitle(ir, "惯犯文件热力")
	if histCard == nil || len(histCard.Items) != 1 || histCard.Items[0] != "internal/a/a.go: total=5 suppressed=1" {
		t.Errorf("历史卡错误: %+v", histCard)
	}
}

func TestArchifyDeterministicAndIDCollisions(t *testing.T) {
	long := "file:" + strings.Repeat("very-long-path/", 8) + "x.go"
	s := &Snapshot{
		Risk: Risk{Level: RiskLow, Score: 10},
		Nodes: []Node{
			{ID: "file:a/b.go", Kind: KindFile, Label: "a/b.go"},
			{ID: "file:a_b.go", Kind: KindFile, Label: "a_b.go"},
			{ID: "1foo", Kind: KindSymbol, Label: "Foo"},
			{ID: "中文/路径", Kind: KindFile, Label: "中文"},
			{ID: long, Kind: KindFile, Label: "long"},
			{ID: "", Kind: KindFile, Label: "empty"},
		},
	}
	before, _ := json.Marshal(s)
	ir, err := BuildArchifyIR(s, ViewOpts{})
	if err != nil {
		t.Fatalf("BuildArchifyIR: %v", err)
	}
	after, _ := json.Marshal(s)
	if string(before) != string(after) {
		t.Errorf("BuildArchifyIR 修改了入参快照")
	}
	ids := map[string]bool{}
	for _, c := range ir.Components {
		if !archifyIDRe.MatchString(c.ID) {
			t.Errorf("清洗后 ID 仍非法: %q", c.ID)
		}
		if ids[c.ID] {
			t.Errorf("清洗后 ID 重复: %q", c.ID)
		}
		ids[c.ID] = true
	}
	want := map[string]string{
		"a/b.go": "file_a_b_go",
		"a_b.go": "file_a_b_go_2",
		"Foo":    "n_1foo",
	}
	for _, c := range ir.Components {
		if w, ok := want[c.Label]; ok && c.ID != w {
			t.Errorf("label=%s ID=%q 期望 %q", c.Label, c.ID, w)
		}
	}
	raw1, err := MarshalArchifyIR(s, ViewOpts{})
	if err != nil {
		t.Fatalf("MarshalArchifyIR: %v", err)
	}
	rev := *s
	rev.Nodes = append([]Node(nil), s.Nodes...)
	for i, j := 0, len(rev.Nodes)-1; i < j; i, j = i+1, j-1 {
		rev.Nodes[i], rev.Nodes[j] = rev.Nodes[j], rev.Nodes[i]
	}
	raw2, err := MarshalArchifyIR(&rev, ViewOpts{})
	if err != nil {
		t.Fatalf("MarshalArchifyIR(rev): %v", err)
	}
	if string(raw1) != string(raw2) {
		t.Errorf("节点顺序变化导致输出不一致（非确定性）")
	}
	if !strings.HasSuffix(string(raw1), "}\n") {
		t.Errorf("JSON 应以换行结尾")
	}
}

func TestArchifyEmptyAndRepoMode(t *testing.T) {
	if _, err := BuildArchifyIR(nil, ViewOpts{}); err != ErrArchifyEmptySnapshot {
		t.Errorf("nil 快照应返回 ErrArchifyEmptySnapshot, got %v", err)
	}
	if _, err := BuildArchifyIR(&Snapshot{}, ViewOpts{}); err != ErrArchifyEmptySnapshot {
		t.Errorf("空快照应返回 ErrArchifyEmptySnapshot, got %v", err)
	}
	ir, err := BuildArchifyIR(archifyFixture(), ViewOpts{RepoMode: true})
	if err != nil {
		t.Fatalf("RepoMode: %v", err)
	}
	if ir.Meta.Title != archifyTitleRepoMap || ir.Meta.Output != archifyOutputRepoMap ||
		!strings.Contains(ir.Meta.Subtitle, "仓库代码地图") {
		t.Errorf("RepoMode meta 错误: %+v", ir.Meta)
	}
	raw, err := MarshalArchifyIR(archifyFixture(), ViewOpts{
		Compare: &ImpactCompare{PrevTaskID: "p", RiskBefore: Risk{Score: 1}, RiskAfter: Risk{Score: 2}},
	})
	if err != nil {
		t.Fatalf("MarshalArchifyIR: %v", err)
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("输出不是合法 JSON: %v", err)
	}
	for _, key := range []string{"schema_version", "diagram_type", "meta", "layout", "components"} {
		if _, ok := m[key]; !ok {
			t.Errorf("IR 缺顶层字段 %q", key)
		}
	}
}

// TestArchifyLongLabelFitsWidthBudget 自动布局组件标签不得超出 Archify
// 256px 组件宽度封顶后的可用标签宽度（线上长路径标签 422 回归）。
func TestArchifyLongLabelFitsWidthBudget(t *testing.T) {
	long := "docs/test-package-fetch-materials-tls-20261020.md"
	fits := &Snapshot{
		Version: SnapshotVersion,
		Nodes:   []Node{{ID: "file:" + long, Kind: KindFile, Label: long, Changed: true, Detail: long}},
	}
	ir, err := BuildArchifyIR(fits, ViewOpts{})
	if err != nil {
		t.Fatal(err)
	}
	c := ir.Components[0]
	if w := archifyLabelWidthPx(c.Label); w > archifyMaxLabelWidthPx {
		t.Fatalf("label 宽度 %.1fpx 超过上限 %dpx: %q", w, archifyMaxLabelWidthPx, c.Label)
	}
	if !strings.HasSuffix(c.Label, "…") || strings.Contains(c.Label, long) {
		t.Fatalf("超宽标签应截断并保尾省略号: %q", c.Label)
	}
	if !strings.Contains(c.Explanation, long) {
		t.Fatalf("完整路径应保留在 explanation: %q", c.Explanation)
	}
	// CJK 宽字符同样受宽度约束（宽字符 8px，不能靠 rune 数兜底）。
	cjk := strings.Repeat("很长的中文目录名称", 6)
	fits.Nodes = []Node{{ID: "file:" + cjk, Kind: KindFile, Label: cjk, Changed: true, Detail: cjk}}
	ir, err = BuildArchifyIR(fits, ViewOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if w := archifyLabelWidthPx(ir.Components[0].Label); w > archifyMaxLabelWidthPx {
		t.Fatalf("CJK label 宽度 %.1fpx 超过上限: %q", w, ir.Components[0].Label)
	}
}
