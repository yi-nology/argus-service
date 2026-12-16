package impactview

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// #222 验收夹具：Helm chart 三套部署路径并行定义 Deployment/frontend + 资源引用
// + values 引用 + sed 占位符 + 技术栈画像。
func TestYAMLHelmSemanticsAndStackProfile(t *testing.T) {
	dir := t.TempDir()
	files := map[string]string{
		"Chart.yaml":                   "apiVersion: v2\nname: demo\nversion: 0.1.0\n",
		"values.yaml":                  "frontend:\n  image: nginx:1\n",
		"dirA/templates/frontend.yaml": "apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: frontend\nspec:\n  template:\n    spec:\n      containers:\n      - name: web\n        image: {{ .Values.frontend.image }}\n        envFrom:\n        - configMapRef:\n            name: frontend-config\n",
		"dirA/templates/service.yaml":  "apiVersion: v1\nkind: Service\nmetadata:\n  name: frontend-svc\n",
		"dirA/templates/ingress.yaml":  "apiVersion: networking.k8s.io/v1\nkind: Ingress\nmetadata:\n  name: frontend-ing\nspec:\n  rules:\n  - http:\n      paths:\n      - backend:\n          serviceName: frontend-svc\n",
		"dirA/templates/config.yaml":   "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: frontend-config\n",
		"dirB/templates/frontend.yaml": "apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: frontend\nspec: {}\n",
		"dirC/frontend.yaml":           "apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: frontend\nspec:\n  foo: __POD_NAMESPACE__\n",
		"deploy.sh":                    "sed -i 's/__POD_NAMESPACE__/prod/g' dirC/frontend.yaml\n",
	}
	for rel, body := range files {
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	snap := Build(context.Background(), Input{
		Dir:          dir,
		ChangedFiles: []string{"dirA/templates/frontend.yaml"},
		MaxCommits:   -1,
		Timeout:      5 * time.Second,
	})
	if !slices.Contains(snap.Stack, "Helm") {
		t.Fatalf("技术栈画像缺 Helm: %v", snap.Stack)
	}
	hasNode := func(id, kind string) bool {
		for _, n := range snap.Nodes {
			if n.ID == id && n.Kind == kind {
				return true
			}
		}
		return false
	}
	if !hasNode("resource:Deployment/frontend", KindResource) {
		t.Fatalf("缺 Deployment/frontend 资源节点: %+v", snap.Nodes)
	}
	if !hasNode("resource:Service/frontend-svc", KindResource) {
		t.Fatalf("缺 Service/frontend-svc 资源节点")
	}
	hasEdge := func(from, to, rel string) bool {
		for _, e := range snap.Edges {
			if e.From == from && e.To == to && e.Rel == rel {
				return true
			}
		}
		return false
	}
	if !hasEdge("resource:Ingress/frontend-ing", "resource:Service/frontend-svc", RelYAMLRef) {
		t.Fatalf("缺 Ingress→Service 资源引用边: %+v", snap.Edges)
	}
	if !hasEdge("file:dirA/templates/frontend.yaml", "file:values.yaml", RelValues) {
		t.Fatalf("缺模板→values 引用边: %+v", snap.Edges)
	}
	if !hasEdge("file:dirC/frontend.yaml", "file:deploy.sh", RelSed) {
		t.Fatalf("缺占位符→sed 部署脚本边: %+v", snap.Edges)
	}
	drift := 0
	for _, e := range snap.Edges {
		if e.Rel == RelDrift {
			drift++
		}
	}
	if drift < 2 {
		t.Fatalf("并行定义漂移边应 >=2（三路径并行定义），实得 %d: %+v", drift, snap.Edges)
	}
	prompt := RenderPromptSection(snap)
	if !strings.Contains(prompt, "技术栈画像") || !strings.Contains(prompt, "Helm") {
		t.Fatalf("提示词段缺技术栈画像: %s", prompt)
	}
	report := RenderReportSection(snap)
	if !strings.Contains(report, "并行定义漂移") || !strings.Contains(report, "frontend") {
		t.Fatalf("报告段缺资源/漂移信息: %s", report)
	}
}
