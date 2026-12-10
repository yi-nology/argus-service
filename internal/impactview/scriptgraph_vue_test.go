package impactview

import (
	"os"
	"path/filepath"
	"testing"
)

// TestVueScriptImports Vue SFC 语言支持（2026-12-11）：<script setup> 块内的
// 相对 import 解析为文件级边（.vue 组件与 .ts 模块）；模板/样式块不参与。
func TestVueScriptImports(t *testing.T) {
	files := map[string]bool{
		"src/components/Button.vue": true,
		"src/api/user.ts":           true,
		"src/views/Home.vue":        true,
	}
	text := `<template><div>{{ msg }}</div></template>
<script setup lang="ts">
import Button from '../components/Button.vue'
import { getUser } from '../api/user'
import Vue from 'vue'
const msg = 'hi'
</script>
<style scoped>.a{color:red}</style>`
	sf := parseScriptFile("src/views/Home.vue", text, files, nil, nil)
	got := map[string]bool{}
	for _, p := range sf.srcs {
		got[p] = true
	}
	if !got["src/components/Button.vue"] || !got["src/api/user.ts"] {
		t.Fatalf("Vue SFC 应解析出 .vue 组件与 .ts 模块两条 import 边，got %v", sf.srcs)
	}
	// 裸名（node_modules 域）不入图
	for _, p := range sf.srcs {
		if p == "vue" || p == "Vue" {
			t.Fatalf("裸名不应入图: %v", sf.srcs)
		}
	}
}

// TestVueScanPathsCollected 扫描收集面包含 .vue（与 codeintel.ScanExts 并集）。
func TestVueScanPathsCollected(t *testing.T) {
	dir := t.TempDir()
	for _, f := range []string{"a.vue", "b.ts", "c.py"} {
		if err := os.WriteFile(filepath.Join(dir, f), []byte("// x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	paths := scanScriptPaths(dir)
	seen := map[string]bool{}
	for _, p := range paths {
		seen[p] = true
	}
	if !seen["a.vue"] || !seen["b.ts"] || !seen["c.py"] {
		t.Fatalf("扫描面应覆盖 .vue/.ts/.py，got %v", paths)
	}
}
