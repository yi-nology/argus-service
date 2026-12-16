// service_impact_export_test.go —— Layer 3 数据出口单测（#230）：
// /tasks/:id/impact?format=json|archify 与 /repos/map?format=json|archify 的
// service 层契约（快照+findings+坐标 / Archify Architecture IR）。

package service

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/yi-nology/argus/internal/domain"
	"github.com/yi-nology/argus/internal/impactview"
	"github.com/yi-nology/argus/internal/plugin"
	"github.com/yi-nology/argus/internal/storage"
)

func impactExportTestService(t *testing.T) (*Service, context.Context, *storage.Task) {
	t.Helper()
	st, err := storage.Open(filepath.Join(t.TempDir(), "impact_export.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	svc := &Service{Store: st, Log: testLogger{}}
	ctx := adminCtx()
	task := storage.NewTask(domain.TaskKindCodeReview, "gitea", "acme", "app", "7")
	task.ResultJSON = `{"findings":[{"file":"internal/a/a.go","line":12,"severity":"high","comment":"空指针风险","by":"go"}]}`
	if err := st.CreateTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	snap := impactview.Snapshot{
		Version: impactview.SnapshotVersion,
		Risk:    impactview.Risk{Level: impactview.RiskHigh, Score: 72, Reasons: []string{"对外暴露"}},
		Changed: []string{"internal/a/a.go"},
		Nodes: []impactview.Node{
			{ID: "file:internal/a/a.go", Kind: impactview.KindFile, Label: "a.go", Changed: true},
			{ID: "pkg:internal/b", Kind: impactview.KindPackage, Label: "internal/b", Depth: 1},
		},
		Edges: []impactview.Edge{{From: "file:internal/a/a.go", To: "pkg:internal/b", Rel: impactview.RelImport}},
	}
	raw, _ := json.Marshal(snap)
	if err := st.MergeTaskArtifacts(ctx, task.ID, map[string]string{
		plugin.ArtifactImpactView: string(raw),
	}); err != nil {
		t.Fatal(err)
	}
	return svc, ctx, task
}

func TestImpactViewJSONAndArchify(t *testing.T) {
	svc, ctx, task := impactExportTestService(t)
	m, ok := svc.ImpactViewJSON(ctx, task.ID)
	if !ok {
		t.Fatal("ImpactViewJSON 应返回数据")
	}
	if m["task_id"] != task.ID || m["platform"] != "gitea" || m["owner"] != "acme" ||
		m["repo"] != "app" || m["number"] != "7" || m["kind"] != domain.TaskKindCodeReview {
		t.Fatalf("任务坐标/元信息缺失：%+v", m)
	}
	fs, ok := m["findings"].([]domain.Finding)
	if !ok || len(fs) != 1 || fs[0].Comment != "空指针风险" || fs[0].Line != 12 {
		t.Fatalf("findings 未透出：%#v", m["findings"])
	}
	if _, ok := m["nodes"]; !ok {
		t.Fatalf("快照节点缺失：%+v", m)
	}
	// JSON 线形态可序列化（handler 走 SuccessRespMsg）。
	if _, err := json.Marshal(m); err != nil {
		t.Fatalf("JSON 序列化失败: %v", err)
	}

	irRaw, ok := svc.ImpactArchifyIR(ctx, task.ID)
	if !ok {
		t.Fatal("ImpactArchifyIR 应返回数据")
	}
	var ir map[string]any
	if err := json.Unmarshal(irRaw, &ir); err != nil {
		t.Fatalf("IR 非合法 JSON: %v", err)
	}
	if ir["schema_version"].(float64) != 1 || ir["diagram_type"] != "architecture" {
		t.Fatalf("IR 头错误：%+v", ir)
	}
	comps, _ := ir["components"].([]any)
	if len(comps) != 2 {
		t.Fatalf("IR 组件数错误：%d", len(comps))
	}
	cards, _ := ir["cards"].([]any)
	foundFindings := false
	for _, c := range cards {
		if cm, ok := c.(map[string]any); ok && cm["title"] == "审查意见（1）" {
			foundFindings = true
		}
	}
	if !foundFindings {
		t.Fatalf("IR 缺少审查意见卡：%+v", cards)
	}
}

func TestImpactExportMissingSnapshot(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "impact_missing.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	svc := &Service{Store: st, Log: testLogger{}}
	ctx := adminCtx()
	task := storage.NewTask(domain.TaskKindCodeReview, "gitea", "acme", "bare", "1")
	if err := st.CreateTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	if _, ok := svc.ImpactViewJSON(ctx, task.ID); ok {
		t.Fatal("无快照任务不应返回 JSON 数据")
	}
	if _, ok := svc.ImpactArchifyIR(ctx, task.ID); ok {
		t.Fatal("无快照任务不应返回 Archify IR")
	}
}

func TestRepoMapJSONAndArchify(t *testing.T) {
	root := t.TempDir()
	bare := repomapSeedRepo(t, root, "mapexport")
	svc := repomapTestService(t, root, bare)
	ctx := context.Background()

	m, err := svc.RepoMapJSON(ctx, "local", "o", "r")
	if err != nil {
		t.Fatalf("RepoMapJSON: %v", err)
	}
	if m["platform"] != "local" || m["owner"] != "o" || m["repo"] != "r" {
		t.Fatalf("仓库坐标缺失：%+v", m)
	}
	nodes, _ := m["nodes"].([]any)
	if len(nodes) == 0 {
		t.Fatalf("仓库地图 JSON 缺节点：%+v", m)
	}
	raw, err := svc.RepoMapArchifyIR(ctx, "local", "o", "r")
	if err != nil {
		t.Fatalf("RepoMapArchifyIR: %v", err)
	}
	var ir map[string]any
	if err := json.Unmarshal(raw, &ir); err != nil {
		t.Fatalf("RepoMap IR 非法 JSON: %v", err)
	}
	meta, _ := ir["meta"].(map[string]any)
	if meta["title"] != "Argus 仓库代码地图" || meta["output"] != "argus-repo-map.architecture.html" {
		t.Fatalf("RepoMap IR meta 错误：%+v", meta)
	}
}
