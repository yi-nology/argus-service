package cmdpolicy_test

import (
	"strings"
	"testing"

	"github.com/oagentkit/tools/cmdpolicy"
)

// tools#236 回归：cmdpolicy.New 必须拒空规则集——零规则时判定面对一切命令
// 放行、样例自检也空转通过 ⇒ 整包静默 no-op 且默认方向 fail-open。

// TestIssue236NewEmptyRulesetFails 空规则集必须 fail-fast。
func TestIssue236NewEmptyRulesetFails(t *testing.T) {
	for _, rules := range [][]cmdpolicy.Rule{nil, {}} {
		p, err := cmdpolicy.New(rules)
		if err == nil {
			t.Fatalf("空规则集必须报错（不得静默 no-op）: rules=%v policy=%v", rules, p)
		}
		if !strings.Contains(err.Error(), "规则集为空") {
			t.Errorf("错误上下文必须说清「空规则集」: %v", err)
		}
		if !strings.Contains(err.Error(), "WithAllowNoRules") {
			t.Errorf("错误必须指出逃逸口（否则调用方无从修复）: %v", err)
		}
	}
}

// TestIssue236AllowNoRulesEscapeHatch 逃逸口：显式声明后空规则集按**原语义**
// 运转（零规则 ⇒ 一切命令 allow，Rule 为空）；且逃逸口不得改变非空路径的
// 行为。
func TestIssue236AllowNoRulesEscapeHatch(t *testing.T) {
	p, err := cmdpolicy.New(nil, cmdpolicy.WithAllowNoRules())
	if err != nil {
		t.Fatalf("显式逃逸口不得报错: %v", err)
	}
	v := p.Decide([]string{"rm", "-rf", "/"})
	if v.Decision != cmdpolicy.DecisionAllow || v.Rule != "" {
		t.Errorf("逃逸口的空策略须按原语义放行: %+v", v)
	}

	// 逃逸口不得改变非空路径的行为：同一批规则，带不带逃逸口判定必须相同。
	rule := cmdpolicy.Rule{Name: "wipe", Prefix: cmdpolicy.Prefix{{"rm"}}, Decision: cmdpolicy.DecisionForbidden,
		Match: []string{"rm -rf /tmp/x"}}
	p1, err := cmdpolicy.New([]cmdpolicy.Rule{rule})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	p2, err := cmdpolicy.New([]cmdpolicy.Rule{rule}, cmdpolicy.WithAllowNoRules())
	if err != nil {
		t.Fatalf("New with escape hatch: %v", err)
	}
	for _, argv := range [][]string{{"rm", "-rf", "/tmp/x"}, {"ls", "-la"}} {
		v1 := p1.Decide(argv)
		v2 := p2.Decide(argv)
		if v1 != v2 {
			t.Errorf("非空路径行为不得因逃逸口改变: argv=%v 无选项=%+v 有选项=%+v", argv, v1, v2)
		}
	}
}

// TestIssue236NonEmptyPathUnchanged 非空路径的判定逐字不变（收紧只发生在
// 空规则集这一条）。
func TestIssue236NonEmptyPathUnchanged(t *testing.T) {
	p, err := cmdpolicy.New([]cmdpolicy.Rule{
		{Name: "push", Prefix: cmdpolicy.Prefix{{"git"}, {"push"}}, Decision: cmdpolicy.DecisionPrompt,
			Match: []string{"git push origin main"}, NotMatch: []string{"git status"}},
		{Name: "wipe", Prefix: cmdpolicy.Prefix{{"rm"}}, Decision: cmdpolicy.DecisionForbidden,
			Match: []string{"rm -rf /tmp/x"}},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	cases := []struct {
		argv []string
		want cmdpolicy.Decision
		rule string
	}{
		{[]string{"git", "push", "origin", "main"}, cmdpolicy.DecisionPrompt, "push"},
		{[]string{"rm", "-rf", "/tmp/x"}, cmdpolicy.DecisionForbidden, "wipe"},
		{[]string{"ls", "-la"}, cmdpolicy.DecisionAllow, ""},
	}
	for _, tc := range cases {
		v := p.Decide(tc.argv)
		if v.Decision != tc.want || v.Rule != tc.rule {
			t.Errorf("Decide(%v) = %+v, want {%v %q}", tc.argv, v, tc.want, tc.rule)
		}
	}
}
