// task_export_internal_test.go —— /tasks/:taskId/impact 的 format 切换契约（#230）：
// 缺省 HTML 走 Archify 优先 + 静态列表兜底；?format=json 走 JSON 信封；
// ?format=archify 直写 Archify IR。

package argus

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/common/ut"
	"github.com/oekit/logx"

	"github.com/yi-nology/argus/internal/config"
	"github.com/yi-nology/argus/internal/domain"
	"github.com/yi-nology/argus/internal/impactview"
	"github.com/yi-nology/argus/internal/plugin"
	"github.com/yi-nology/argus/internal/service"
	"github.com/yi-nology/argus/internal/storage"
)

func TestTaskImpactFormatSwitches(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "impact_handler.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	svc := &service.Service{Store: st, Cfg: &config.Config{}, Log: logx.Nop()}
	ctx := service.ContextWithScope(context.Background(), "admin")
	task := storage.NewTask(domain.TaskKindCodeReview, "gitea", "acme", "app", "9")
	if err := st.CreateTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	snap := impactview.Snapshot{
		Version: impactview.SnapshotVersion,
		Risk:    impactview.Risk{Level: impactview.RiskMedium, Score: 40},
		Changed: []string{"internal/a/a.go"},
		Nodes: []impactview.Node{
			{ID: "file:internal/a/a.go", Kind: impactview.KindFile, Label: "a.go", Changed: true},
		},
	}
	raw, _ := json.Marshal(snap)
	if err := st.MergeTaskArtifacts(ctx, task.ID, map[string]string{
		plugin.ArtifactImpactView: string(raw),
	}); err != nil {
		t.Fatal(err)
	}
	old := Svc
	SetService(svc)
	t.Cleanup(func() { SetService(old) })

	h := server.New()
	h.GET("/tasks/:taskId/impact", TaskImpact)

	wJSON := ut.PerformRequest(h.Engine, "GET", "/tasks/"+task.ID+"/impact?format=json", nil)
	if wJSON.Code != http.StatusOK {
		t.Fatalf("format=json 失败: %d %s", wJSON.Code, wJSON.Body.String())
	}
	var env struct {
		Code int            `json:"code"`
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal(wJSON.Body.Bytes(), &env); err != nil || env.Data["task_id"] != task.ID {
		t.Fatalf("JSON 信封错误: err=%v body=%s", err, wJSON.Body.String())
	}
	if ct := string(wJSON.Header().Peek("Content-Type")); !strings.Contains(ct, "application/json") {
		t.Fatalf("format=json Content-Type=%q", ct)
	}

	wIR := ut.PerformRequest(h.Engine, "GET", "/tasks/"+task.ID+"/impact?format=archify", nil)
	if wIR.Code != http.StatusOK {
		t.Fatalf("format=archify 失败: %d %s", wIR.Code, wIR.Body.String())
	}
	if !strings.Contains(wIR.Body.String(), `"diagram_type": "architecture"`) {
		t.Fatalf("archify 响应不是架构 IR: %s", wIR.Body.String())
	}
	if cd := string(wIR.Header().Peek("Content-Disposition")); !strings.Contains(cd, "argus-impact.architecture.json") {
		t.Fatalf("archify 缺导出文件名: %q", cd)
	}

	wHTML := ut.PerformRequest(h.Engine, "GET", "/tasks/"+task.ID+"/impact", nil)
	if wHTML.Code != http.StatusOK || !strings.Contains(strings.ToLower(wHTML.Body.String()), "<!doctype html>") {
		t.Fatalf("默认 HTML 行为回归: code=%d body=%.120s", wHTML.Code, wHTML.Body.String())
	}
	for _, hdr := range [][2]string{
		{"X-Content-Type-Options", "nosniff"},
		{"X-Frame-Options", "SAMEORIGIN"},
		{"Referrer-Policy", "strict-origin-when-cross-origin"},
	} {
		if got := string(wHTML.Header().Peek(hdr[0])); got != hdr[1] {
			t.Fatalf("HTML 安全头 %s=%q，期望 %q", hdr[0], got, hdr[1])
		}
	}
}
