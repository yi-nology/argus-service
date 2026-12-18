package impactview

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestJSImportMultilineAndAliases 多行 import + tsconfig paths + workspace
// package.json 入口解析（v2026-12-18）：真实 monorepo 跨包依赖不再断边。
func TestJSImportMultilineAndAliases(t *testing.T) {
	dir := t.TempDir()
	sgFile(t, dir, "tsconfig.base.json", `{
  // 注释容忍（JSONC）
  "compilerOptions": {
    "baseUrl": ".",
    "paths": {
      "@kcc/api-client": ["packages/api-client/src/index.ts"],
      "@/*": ["apps/web/src/*"],
    },
  },
}`)
	sgFile(t, dir, "packages/api-client/package.json", `{"name":"@kcc/api-client","main":"./src/index.ts"}`)
	sgFile(t, dir, "packages/api-client/src/index.ts", `export * from './ai-gateway'`)
	sgFile(t, dir, "packages/api-client/src/ai-gateway.ts", `export function listPools() { return [] }`)
	sgFile(t, dir, "apps/web/src/adapter.ts", `import {
  listPools,
} from '@kcc/api-client'
export const x = listPools`)
	sgFile(t, dir, "apps/web/src/panel.vue", `<script setup lang="ts">
import {
  x,
} from './adapter'
</script>`)
	// package.json main 入口（无 tsconfig 路径映射）单独覆盖
	sgFile(t, dir, "packages/util/package.json", `{"name":"@kcc/util","main":"./src/idx.ts"}`)
	sgFile(t, dir, "packages/util/src/idx.ts", `export const ut = 1`)
	sgFile(t, dir, "apps/web/src/view.ts", `import { ut } from '@kcc/util'
import { x } from '@/adapter'`)
	s := Build(context.Background(), Input{
		Dir: dir,
		ChangedFiles: []string{
			"packages/api-client/src/ai-gateway.ts",
			"packages/util/src/idx.ts",
		},
		MaxCommits: -1, Timeout: 5 * time.Second,
	})
	hasEdge := func(from, to string) bool {
		for _, e := range s.Edges {
			if e.From == "file:"+from && e.To == "file:"+to && e.Rel == RelSource {
				return true
			}
		}
		return false
	}
	// ai-gateway → index（export * 重导出）→ adapter（多行 @kcc/api-client 别名）
	if !hasEdge("packages/api-client/src/ai-gateway.ts", "packages/api-client/src/index.ts") {
		t.Fatalf("缺 ai-gateway → index 边: %+v", s.Edges)
	}
	if !hasEdge("packages/api-client/src/index.ts", "apps/web/src/adapter.ts") {
		t.Fatalf("缺 index → adapter（多行 + tsconfig 别名）边: %+v", s.Edges)
	}
	// adapter → panel.vue（Vue 多行相对 import）
	if !hasEdge("apps/web/src/adapter.ts", "apps/web/src/panel.vue") {
		t.Fatalf("缺 adapter → panel.vue（多行相对 import）边: %+v", s.Edges)
	}
	// util idx → view（package.json main 入口）
	if !hasEdge("packages/util/src/idx.ts", "apps/web/src/view.ts") {
		t.Fatalf("缺 util → view（package.json main 入口）边: %+v", s.Edges)
	}
	// view 经 @/* 别名反查 adapter
	if !hasEdge("apps/web/src/adapter.ts", "apps/web/src/view.ts") {
		t.Fatalf("缺 adapter → view（@/* 通配别名）边: %+v", s.Edges)
	}
}

// TestScriptClosureUniqueAffectedAndHubCut 唯一受影响计数 + 枢纽截断：
// 同一受影响文件经多个改动源只计一次；高扇入枢纽入图但不向深层扩散。
func TestScriptClosureUniqueAffectedAndHubCut(t *testing.T) {
	dir := t.TempDir()
	sgFile(t, dir, "src/a.ts", "export const a = 1")
	sgFile(t, dir, "src/z.ts", "export const z = 2")
	sgFile(t, dir, "src/one.ts", "import { a } from './a'\nimport { z } from './z'")
	sgFile(t, dir, "src/two.ts", "import { a } from './a'")
	// hub 被 30 个文件装载（≥ scriptHubFanout），a 改动波及 hub 但不扩散到 30 个用户
	sgFile(t, dir, "src/hub.ts", "import { a } from './a'")
	for i := 0; i < scriptHubFanout+6; i++ {
		sgFile(t, dir, "users/u"+strconv.Itoa(i)+".ts", "import { } from '../src/hub'")
	}
	sgFile(t, dir, "src/z_user.ts", "import { z } from './z'")
	s := Build(context.Background(), Input{
		Dir: dir, ChangedFiles: []string{"src/a.ts", "src/z.ts"},
		MaxCommits: -1, Timeout: 5 * time.Second,
	})
	has := func(id string) bool {
		for _, n := range s.Nodes {
			if n.ID == id {
				return true
			}
		}
		return false
	}
	if !has("file:src/one.ts") || !has("file:src/two.ts") || !has("file:src/z_user.ts") {
		t.Fatalf("直接受影响文件缺失: %+v", nodeIDs(s))
	}
	if !has("file:src/hub.ts") {
		t.Fatalf("枢纽自身应作为受影响节点入图")
	}
	if has("file:users/u0.ts") {
		t.Fatalf("枢纽下游不应被展开（hub cutoff 失效）")
	}
	// 唯一计数：affected 节点数 = 非 changed 文件节点数（one/two/z_user/hub）
	affectedNodes := 0
	for _, n := range s.Nodes {
		if !n.Changed && n.Kind == KindFile {
			affectedNodes++
		}
	}
	if affectedNodes != 4 {
		t.Fatalf("唯一受影响文件应为 4，实得 %d: %v", affectedNodes, nodeIDs(s))
	}
	foundNote := false
	for _, n := range s.Notes {
		if strings.Contains(n, "枢纽文件停止深层扩散") {
			foundNote = true
		}
	}
	if !foundNote {
		t.Fatalf("枢纽截断应在 Notes 留痕: %v", s.Notes)
	}
}

// TestScriptClosureBudgetFairAcrossChanged 同层轮转预算：单改动源 405 个直接
// 装载方不能把 MaxScriptTargets 吃光，字典序靠后的改动源仍保留直接受影响方。
func TestScriptClosureBudgetFairAcrossChanged(t *testing.T) {
	dir := t.TempDir()
	sgFile(t, dir, "src/a.ts", "export const a = 1")
	sgFile(t, dir, "src/z.ts", "export const z = 2")
	sgFile(t, dir, "src/z_user.ts", "import { z } from './z'")
	for i := 0; i < MaxScriptTargets+5; i++ {
		sgFile(t, dir, "imps/i"+strconv.Itoa(i)+".ts", "import { a } from '../src/a'")
	}
	s := sgSnap("src/a.ts", "src/z.ts")
	affected, _ := buildScriptLayer(context.Background(), dir, s, time.Now().Add(10*time.Second))
	if affected != MaxScriptTargets {
		t.Fatalf("预算应打满 %d，实得 %d", MaxScriptTargets, affected)
	}
	found := false
	for _, n := range s.Nodes {
		if n.ID == "file:src/z_user.ts" {
			found = true
		}
	}
	if !found {
		t.Fatalf("预算被 a.ts 吃光，z.ts 的直接受影响方被饿死")
	}
}

// TestYAMLUnrelatedResourcesExcluded YAML 语义层不再把全仓无关资源塞进纯 TS MR。
func TestYAMLUnrelatedResourcesExcluded(t *testing.T) {
	dir := t.TempDir()
	sgFile(t, dir, "src/app.ts", "export const x = 1")
	sgFile(t, dir, "build/nslock-secret.yaml", "apiVersion: v1\nkind: Secret\nmetadata:\n  name: nslock\n")
	sgFile(t, dir, "example/manifest.yaml", "apiVersion: resource.k8s.io/v1\nkind: ResourceClaimTemplate\nmetadata:\n  name: tokenizer-models\n")
	s := Build(context.Background(), Input{
		Dir: dir, ChangedFiles: []string{"src/app.ts"}, MaxCommits: -1, Timeout: 5 * time.Second,
	})
	for _, n := range s.Nodes {
		if n.Kind == KindResource {
			t.Fatalf("无关 YAML 资源不应入快照: %+v", n)
		}
	}
	for _, n := range s.Notes {
		if strings.Contains(n, "YAML/Helm 语义图补充") {
			t.Fatalf("无相关 YAML 不应产出语义边注记: %v", s.Notes)
		}
	}
}

// TestMermaidPrioritizesAffected 大改动集下评论图仍保留受影响节点（不再被
// 24 个改动文件槽位挤成纯改动清单）。
func TestMermaidPrioritizesAffected(t *testing.T) {
	s := &Snapshot{Version: SnapshotVersion, Changed: []string{}}
	for i := 0; i < 30; i++ {
		id := "file:c" + strconv.Itoa(i) + ".go"
		s.Changed = append(s.Changed, id)
		s.Nodes = append(s.Nodes, Node{ID: id, Kind: KindFile, Label: id, Changed: true})
	}
	s.Nodes = append(s.Nodes,
		Node{ID: "file:aff1.go", Kind: KindFile, Label: "aff1.go"},
		Node{ID: "file:aff2.go", Kind: KindFile, Label: "aff2.go"},
	)
	s.Edges = append(s.Edges,
		Edge{From: "file:c0.go", To: "file:aff1.go", Rel: RelSource},
		Edge{From: "file:c1.go", To: "file:aff2.go", Rel: RelSource},
	)
	src, _ := RenderMermaidWithStats(s)
	if !strings.Contains(src, "aff1.go") || !strings.Contains(src, "aff2.go") {
		t.Fatalf("受影响节点被改动文件挤出评论图:\n%s", src)
	}
	if strings.Count(src, `"]`) > MaxMermaidNodes {
		t.Fatalf("节点数超限:\n%s", src)
	}
}

// TestTouchesEntrypointCalibrated 入口面启发式：前端 route 组件/文件名不误判，
// 后端 handler 目录与 main 仍命中。
func TestTouchesEntrypointCalibrated(t *testing.T) {
	cases := []struct {
		files []string
		syms  []symHits
		want  bool
	}{
		{[]string{"apps/console-web/src/views/ai-infra/gateway/routes/RouteFormDrawer.vue"}, nil, false},
		{[]string{"apps/console-web/src/features/ai-infra/gateway/domain/inferencePoolRouteRules.ts"}, nil, false},
		{[]string{"internal/api/handler/user.go"}, nil, true},
		{[]string{"cmd/argus/main.go"}, nil, true},
		{[]string{"pkg/user/user_handler.go"}, nil, true},
		{nil, []symHits{{Name: "userHandler"}}, true},
		{nil, []symHits{{Name: "remain"}}, false},
	}
	for _, c := range cases {
		if got := touchesEntrypoint(c.files, c.syms); got != c.want {
			t.Fatalf("touchesEntrypoint(%v,%v)=%v want %v", c.files, c.syms, got, c.want)
		}
	}
}

// TestDiffScriptFunctionsNewFileNoNote 新文件应识别为新增（函数按 added 报出）
// 而不是逐文件刷「base 版本不可达」注记。
func TestDiffScriptFunctionsNewFileNoNote(t *testing.T) {
	dir := t.TempDir()
	gitInit(t, dir)
	writeAndCommit(t, dir, "src/old.ts", "export const x = 1\n", "base")
	if err := os.WriteFile(filepath.Join(dir, "src/new.ts"),
		[]byte("export function hi() {\n  return 1\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	fds, notes := diffScriptFunctions(context.Background(), dir, "HEAD", []string{"src/new.ts"}, nil)
	if len(notes) != 0 {
		t.Fatalf("新文件不应有 base 不可达注记: %v", notes)
	}
	if got := fdStatusOf(fds, "hi"); got != FuncAdded {
		t.Fatalf("新文件函数应报 added，实得 %q (%+v)", got, fds)
	}
	// base 参照整体不可达：只记一条，不逐文件刷屏
	_, notes = diffScriptFunctions(context.Background(), dir, "no-such-ref", []string{"src/new.ts", "src/old.ts"}, nil)
	if len(notes) != 1 || !strings.Contains(notes[0], "base 参照不可达") {
		t.Fatalf("不可达 base 应只记一条注记: %v", notes)
	}
}
