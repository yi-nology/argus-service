// mutex_test.go —— 技能互斥与 A/B 对比（#OCR 适配）确定性裁决回归。
package dispatch

import (
	"strings"
	"testing"

	"github.com/oekit/logx"

	"github.com/yi-nology/argus/internal/domain"
	"github.com/yi-nology/argus/internal/plugin"
)

// regMutex 带互斥组声明的注册行。
func regMutex(name, group string, priority int) *Registration {
	r := &Registration{
		Manifest: plugin.AgentManifest{Name: name, Skills: []string{plugin.SkillCodeReview},
			Mutex: group, Priority: priority},
		Plugin:  &nopPlugin{manifest: plugin.AgentManifest{Name: name}},
		Enabled: true,
	}
	return r
}

func namesOf(sel []Selection) []string {
	out := make([]string, 0, len(sel))
	for _, s := range sel {
		out = append(out, s.Reg.Manifest.Name)
	}
	return out
}

// TestApplyMutexExclusive 互斥收口：priority 降序定优胜者、余者让位注记、
// lock 插件豁免压制、无组/单成员原样通过。
func TestApplyMutexExclusive(t *testing.T) {
	d := NewDispatcher(NewRegistry(), logx.Nop()).WithMutexMode(plugin.MutexModeExclusive)
	sel := []Selection{
		{Reg: regMutex("correctness", "ext-review", 0)},
		{Reg: regMutex("ocr", "ext-review", 20)},
		{Reg: reg("security", []string{plugin.SkillCodeReview})}, // 无组：独立专家
		{Reg: regMutex("solo", "lonely", 0)},                     // 单成员组：no-op
	}
	keep, notes := d.ApplyMutex(sel)
	// 稳定序：无组成员按输入序先落（security），组按组名典序处理（ext-review →
	// lonely），组内优胜者入列。
	if got := strings.Join(namesOf(keep), ","); got != "security,ocr,solo" {
		t.Fatalf("keep = %q, want %q", got, "security,ocr,solo")
	}
	if !containsNote(notes, "correctness 让位于 ocr") {
		t.Fatalf("缺让位注记: %v", notes)
	}
	if containsNote(notes, "security") || containsNote(notes, "solo") {
		t.Fatalf("无组/单成员不应产生注记: %v", notes)
	}

	// lock 豁免：lock 成员不是优胜者也保留
	sel2 := []Selection{
		{Reg: regMutex("ocr", "g", 20)},
		{Reg: func() *Registration { r := regMutex("security", "g", 0); r.LockRepoConfig = true; return r }()},
	}
	keep2, notes2 := d.ApplyMutex(sel2)
	if len(keep2) != 2 {
		t.Fatalf("lock 插件必须豁免压制: %v", namesOf(keep2))
	}
	if !containsNote(notes2, "security 保留（lock 插件豁免压制）") {
		t.Fatalf("缺 lock 豁免注记: %v", notes2)
	}
}

// TestApplyMutexAB 对比模式：组内全跑 + 成团结战报注记。
func TestApplyMutexAB(t *testing.T) {
	d := NewDispatcher(NewRegistry(), logx.Nop()).WithMutexMode(plugin.MutexModeAB)
	sel := []Selection{
		{Reg: regMutex("correctness", "ext-review", 0)},
		{Reg: regMutex("ocr", "ext-review", 20)},
	}
	keep, notes := d.ApplyMutex(sel)
	if len(keep) != 2 {
		t.Fatalf("ab 模式应全跑，got %v", namesOf(keep))
	}
	if !containsNote(notes, "A/B 对比组 ext-review") || !containsNote(notes, "∥") {
		t.Fatalf("缺 A/B 成团结注记: %v", notes)
	}
}

// TestBuildABCompare 独有/共识计数：按 By 归因拆分（合并条目多来源=共识）。
func TestBuildABCompare(t *testing.T) {
	sel := []Selection{
		{Reg: regMutex("correctness", "ext-review", 0)},
		{Reg: regMutex("ocr", "ext-review", 20)},
		{Reg: reg("security", []string{plugin.SkillCodeReview})}, // 组外：不计入
	}
	findings := []domain.Finding{
		{By: "ocr"},             // ocr 独有
		{By: "ocr"},             // ocr 独有
		{By: "correctness"},     // correctness 独有
		{By: "correctness,ocr"}, // 共识
		{By: "security"},        // 组外，不计
	}
	rep := BuildABCompare(findings, sel)
	if rep == nil || len(rep.Groups) != 1 {
		t.Fatalf("应产出 1 组对比: %+v", rep)
	}
	g := rep.Groups[0]
	if g.Exclusive["ocr"] != 2 || g.Exclusive["correctness"] != 1 || g.Shared != 1 || g.Total != 4 {
		t.Fatalf("计数错: %+v", g)
	}
}

// TestApplyMutexModeInvalid 非法模式词表按 exclusive 兜底（不炸、有告警语义）。
func TestApplyMutexModeInvalid(t *testing.T) {
	d := NewDispatcher(NewRegistry(), logx.Nop()).WithMutexMode("bogus")
	if d.MutexMode() != plugin.MutexModeExclusive {
		t.Fatalf("非法模式应兜底 exclusive，got %q", d.MutexMode())
	}
}

func containsNote(notes []string, sub string) bool {
	for _, n := range notes {
		if strings.Contains(n, sub) {
			return true
		}
	}
	return false
}

// TestApplyMutexNotesMissingMembers 对比面缺角可见（合理性）：注册表里同组但
// 未入选（仓库配置排除/停用）的成员必须出「对比面不完整」注记，不许静默缺席。
func TestApplyMutexNotesMissingMembers(t *testing.T) {
	reg := NewRegistry()
	_ = reg.Register(regMutex("correctness", "ext-review", 0))
	_ = reg.Register(regMutex("ocr", "ext-review", 20))
	d := NewDispatcher(reg, logx.Nop()).WithMutexMode(plugin.MutexModeAB)

	// 仅 correctness 入选（模拟 ocr 被仓库 use/disable 排除）
	keep, notes := d.ApplyMutex([]Selection{{Reg: regMutex("correctness", "ext-review", 0)}})
	if len(keep) != 1 {
		t.Fatalf("keep = %v", namesOf(keep))
	}
	if !containsNote(notes, "ocr 未入选") || !containsNote(notes, "对比面不完整") {
		t.Fatalf("缺『对比面不完整』注记: %v", notes)
	}
}
