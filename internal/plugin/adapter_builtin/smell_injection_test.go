package adapter_builtin

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yi-nology/argus/internal/plugin"
)

// #241 review-playbook skill 已含 12 类坏味词表时不再重复注入内置坏味段；
// 无 skill 时内置段仍注入一次（覆盖不能丢）。
func TestBuildReviewSystem_SmellChecklistSingleInjection(t *testing.T) {
	const marker = "===【代码坏味检查表"
	r, err := NewReviewer(plugin.AgentManifest{Name: "req"}, "correctness", &fakeGen{}, nil, nil)
	if err != nil {
		t.Fatalf("NewReviewer: %v", err)
	}

	bare := r.buildReviewSystem(plugin.Task{}, "")
	if strings.Count(bare, marker) != 1 {
		t.Fatalf("无 skill 时内置坏味段应出现 1 次，实得 %d", strings.Count(bare, marker))
	}

	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "skills", "review-playbook", "SKILL.md"))
	if err != nil {
		t.Fatalf("读取 review-playbook skill 失败: %v", err)
	}
	r.skillText = string(raw)
	withSkill := r.buildReviewSystem(plugin.Task{}, "")
	if strings.Count(withSkill, marker) != 0 {
		t.Fatalf("已有 review-playbook skill 时不应再注入内置坏味段，实得 %d 次", strings.Count(withSkill, marker))
	}
	if !strings.Contains(withSkill, "口径重复") {
		t.Fatal("skill 文本应保留坏味词表")
	}
}
