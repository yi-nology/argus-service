package adapter_builtin

import (
	"strings"
	"testing"

	"github.com/yi-nology/argus/internal/plugin"
)

// v3.52.0：跨轮一致性段只在 ArtifactPrevFindings 存在时出现，并回指路径纪律。
func TestGuidelinesPrompt_PrevFindings(t *testing.T) {
	if out := guidelinesPrompt(plugin.Task{}); strings.Contains(out, "上轮已提出的意见") {
		t.Fatalf("无历史意见不应出现该段: %q", out)
	}
	task := plugin.Task{Artifacts: map[string]string{
		plugin.ArtifactPrevFindings: "- src/a.go:10 [MEDIUM] 意见一",
	}}
	out := guidelinesPrompt(task)
	if !strings.Contains(out, "上轮已提出的意见") || !strings.Contains(out, "意见一") {
		t.Fatalf("应含跨轮段与内容: %q", out)
	}
	if !strings.Contains(out, "路径纪律") {
		t.Fatalf("应回指路径纪律: %q", out)
	}
}

// guidelinesPrompt 全工件段：仓库指引 / 高误报模式 / OCR·码图·影响面循环段
// 都只在对应工件存在时注入——此前只有 PrevFindings 段有测试，其余段零覆盖。
func TestGuidelinesPrompt_AllArtifactSections(t *testing.T) {
	task := plugin.Task{Artifacts: map[string]string{
		plugin.ArtifactReviewGuidelines:   "GUIDE-TEXT",
		plugin.ArtifactReviewHints:        "HINT-TEXT",
		plugin.ArtifactOCRTriage:          "OCR-TRIAGE",
		plugin.ArtifactOCRRules:           "OCR-RULES",
		plugin.ArtifactCodegraphTouched:   "CODEGRAPH",
		plugin.ArtifactRelatedContracts:   "CONTRACTS",
		plugin.ArtifactImpactSummary:      "IMPACT",
		plugin.ArtifactDeterministicFacts: "FACTS",
		plugin.ArtifactArchAnalysis:       "ARCH-ANALYSIS",
	}}
	out := guidelinesPrompt(task)
	for _, want := range []string{
		"GUIDE-TEXT", "HINT-TEXT", "OCR-TRIAGE", "OCR-RULES",
		"CODEGRAPH", "CONTRACTS", "IMPACT", "FACTS", "ARCH-ANALYSIS",
		"仓库自定义审查指引", "历史高误报模式",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("缺段/内容 %q:\n%s", want, out)
		}
	}
}

// #201 事实类断言纪律：prompt 必须含三类纪律锚点（变更后代码为准 / 版本先取证 /
// 哈希先算再说）。
func TestSystemPromptFactDiscipline(t *testing.T) {
	r := &Reviewer{manifest: plugin.AgentManifest{Name: "correctness"}}
	sys := r.systemPrompt()
	for _, want := range []string{
		"事实类断言纪律", "本 diff 变更后", "取不到版本事实时只能作 low",
		"先算再说", "deterministic_facts",
	} {
		if !strings.Contains(sys, want) {
			t.Fatalf("systemPrompt 缺纪律锚点 %q", want)
		}
	}
}
