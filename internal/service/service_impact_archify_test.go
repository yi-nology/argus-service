package service

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yi-nology/argus/internal/archifyclient"
	"github.com/yi-nology/argus/internal/config"
	"github.com/yi-nology/argus/internal/impactview"
	"github.com/yi-nology/argus/internal/plugin"
	"github.com/yi-nology/argus/internal/storage"
)

func TestImpactViewHTMLProxyAndFallback(t *testing.T) {
	ctx := context.Background()
	st, err := storage.Open(filepath.Join(t.TempDir(), "argus.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	task := storage.NewTask("code_review", "gitea", "acme", "demo", "42")
	task.ID = "t-archify-render-1"
	task.Status = storage.StatusDone
	if err := st.CreateTask(ctx, task); err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	snap := &impactview.Snapshot{
		Version: impactview.SnapshotVersion,
		Changed: []string{"src/app.ts"},
		Nodes: []impactview.Node{
			{ID: "file:src/app.ts", Kind: impactview.KindFile, Label: "app.ts", Changed: true, Detail: "src/app.ts"},
			{ID: "pkg:src", Kind: impactview.KindPackage, Label: "src", Detail: "src", Depth: 1},
		},
		Edges: []impactview.Edge{
			{From: "file:src/app.ts", To: "pkg:src", Rel: impactview.RelImport},
		},
		Risk: impactview.Risk{Level: impactview.RiskMedium, Score: 55},
	}
	snapJSON, _ := json.Marshal(snap)
	if err := st.MergeTaskArtifacts(ctx, task.ID, map[string]string{
		plugin.ArtifactImpactView: string(snapJSON),
	}); err != nil {
		t.Fatalf("MergeTaskArtifacts: %v", err)
	}

	// 1. 配置健康的 argus-archify 容器时委托代理渲染。
	goodSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/render" {
			t.Fatalf("unexpected path %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte("<!doctype html><html>archify-proxied</html>"))
	}))
	defer goodSrv.Close()

	svc := &Service{
		Cfg:     &config.Config{ArchifyURL: goodSrv.URL},
		Store:   st,
		Log:     testLogger{},
		Archify: archifyclient.New(goodSrv.URL, 0),
	}
	body, ok := svc.ImpactViewHTML(ctx, task.ID)
	if !ok || !strings.Contains(body, "archify-proxied") {
		t.Fatalf("expected proxied Archify HTML, got ok=%v body=%s", ok, body)
	}

	// 2. 远端返回 500 时 fail-open 自动回退至静态列表降级页。
	badSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer badSrv.Close()

	svc.Archify = archifyclient.New(badSrv.URL, 0)
	body, ok = svc.ImpactViewHTML(ctx, task.ID)
	if !ok || !strings.Contains(body, "Argus 影响面视图") || !strings.Contains(body, "无图形降级视图") {
		t.Fatalf("expected fail-open fallback to static list HTML, got ok=%v body=%s", ok, body[:min(len(body), 200)])
	}
}

func TestRepoMapHTMLProxyAndFallback(t *testing.T) {
	root := t.TempDir()
	bare := repomapSeedRepo(t, root, "archmap")
	svc := repomapTestService(t, root, bare)
	svc.Log = testLogger{}
	ctx := context.Background()

	// 1. 未配置 Archify 渲染器：默认入口返回静态列表降级页（不再自绘地图）。
	page, err := svc.RepoMapHTML(ctx, "local", "o", "r")
	if err != nil {
		t.Fatalf("RepoMapHTML fallback: %v", err)
	}
	if !strings.Contains(page, "Argus 仓库代码地图") || !strings.Contains(page, "无图形降级视图") {
		t.Fatalf("repo map 降级页内容异常: %.200s", page)
	}

	// 2. 配置 Archify 后默认入口委托外部渲染器。
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/render" {
			t.Fatalf("unexpected path %s", r.URL.Path)
		}
		_, _ = w.Write([]byte("<!doctype html><html>archify-repo-proxied</html>"))
	}))
	defer fake.Close()
	svc.Archify = archifyclient.New(fake.URL, 0)
	page, err = svc.RepoMapHTML(ctx, "local", "o", "r")
	if err != nil || !strings.Contains(page, "archify-repo-proxied") {
		t.Fatalf("expected proxied Archify repo map, err=%v body=%.200s", err, page)
	}
}
