package adapter_builtin

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/oagentkit/llm"
	"github.com/oagentkit/skillkit/skill"
	"github.com/yi-nology/argus/internal/plugin"
)

// ---------- 补缺分支：skill 解析失败跳过 / 无 hook 单轮 / 任务预算注入 ----------

// TestEnsureSkillText_SkipsUnresolvableRef 解析失败的 ref 被 continue 跳过，
// 不拖垮同批其余 skill（builtin_react 的 skill 解析容错分支）。
func TestEnsureSkillText_SkipsUnresolvableRef(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "ok.md"), []byte("OK-SKILL\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	sp := skill.NewFileProvider(root)
	r, err := NewReviewer(plugin.AgentManifest{Name: "req"}, "sec", &fakeGen{},
		[]string{"ok", "missing"}, sp)
	if err != nil {
		t.Fatal(err)
	}
	r.ensureSkillText(context.Background())
	got := r.skillPromptText()
	if !strings.Contains(got, "OK-SKILL") {
		t.Fatalf("可解析 skill 应入文本: %q", got)
	}
}

// TestInvoke_NoToolsHookFallsToSingle 无 toolsHook 时 Invoke 直走单轮
// （toolsHook 非 nil 的 ReAct 降级路径已有测试，直连路径此前零覆盖）。
func TestInvoke_NoToolsHookFallsToSingle(t *testing.T) {
	g := &fakeGen{jsonOut: `{"findings":[{"file":"a.go","comment":"c"}]}`}
	r, err := NewReviewer(plugin.AgentManifest{Name: "req"}, "sec", g, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	res, err := r.Invoke(context.Background(), plugin.Task{})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Findings) != 1 || g.calls != 1 {
		t.Fatalf("直连单轮应恰好一次生成得 1 条: findings=%d calls=%d", len(res.Findings), g.calls)
	}
	if res.Status != plugin.StatusCompleted {
		t.Fatalf("直连单轮应落 completed，得到 %q", res.Status)
	}
}

// budgetGen fakeGen + BudgetInjector：invokeSingle 的任务预算注入分支
// （llm 实现 BudgetInjector 且 task.Budget 非 nil 时 WithBudget 换绑）。
type budgetGen struct {
	fakeGen
	injected int
}

func (b *budgetGen) WithBudget(llm.TokenAccountant) llm.Generator {
	b.injected++
	return b
}

func TestInvokeSingle_InjectsTaskBudget(t *testing.T) {
	g := &budgetGen{}
	g.jsonOut = `{"findings":[]}`
	r, err := NewReviewer(plugin.AgentManifest{Name: "req"}, "sec", g, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.invokeSingle(context.Background(), plugin.Task{Budget: llm.NewBudget(100)}); err != nil {
		t.Fatal(err)
	}
	if g.injected != 1 {
		t.Fatalf("WithBudget 应被调用 1 次, got %d", g.injected)
	}
}
