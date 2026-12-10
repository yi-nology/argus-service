package impactview

import "testing"

// TestYAMLHelmLexical YAML/Helm 词法面（2026-12-11 第二片）：define→defs、
// include/template 完整名→tokens（caller 边机制复用）、kustomize 路径引用→srcs。
func TestYAMLHelmLexical(t *testing.T) {
	files := map[string]bool{
		"charts/app/templates/_helpers.tpl": true,
		"charts/app/values.yaml":            true,
		"overlays/prod/kustomization.yaml":  true,
		"overlays/prod/replica-patch.yaml":  true,
		"base/deployment.yaml":              true,
	}
	// Helm 模板：include 两个命名模板
	sf := parseScriptFile("charts/app/templates/deploy.yaml", `apiVersion: apps/v1
kind: Deployment
metadata:
  name: {{ include "app.fullname" . }}
  labels:
    {{- include "app.labels" . | nindent 4 }}
spec: {}
`, files, nil, nil)
	if len(sf.tokens) != 2 || !sf.tokens["app.fullname"] || !sf.tokens["app.labels"] {
		t.Fatalf("include 名应入 tokens，got %v", sf.tokens)
	}
	// Helm helper：define 入 defs
	helpers := parseScriptFile("charts/app/templates/_helpers.tpl", `{{- define "app.fullname" -}}x{{- end }}
{{- define "app.labels" -}}y{{- end }}
`, files, nil, nil)
	if len(helpers.defs) != 2 {
		t.Fatalf("define 名应入 defs，got %v", helpers.defs)
	}
	// kustomize：列表项与 patches[].path 引用 → srcs
	k := parseScriptFile("overlays/prod/kustomization.yaml", `resources:
- ../../base/deployment.yaml
patches:
- path: replica-patch.yaml
`, files, nil, nil)
	got := map[string]bool{}
	for _, p := range k.srcs {
		got[p] = true
	}
	if !got["base/deployment.yaml"] || !got["overlays/prod/replica-patch.yaml"] {
		t.Fatalf("kustomize 路径引用应入 srcs，got %v", k.srcs)
	}
}
