package reposettings

import "testing"

func TestParseDecisionCIPolicy(t *testing.T) {
	s, err := Parse([]byte(`{"decision_ci_policy":"degrade"}`))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if s.DecisionCIPolicy == nil || *s.DecisionCIPolicy != DecisionCIPolicyDegrade {
		t.Fatalf("decision_ci_policy = %v", s.DecisionCIPolicy)
	}
	if s.IsZero() {
		t.Fatal("非空配置被判 IsZero")
	}
	if got := s.DecisionCIPolicyOf(); got != DecisionCIPolicyDegrade {
		t.Fatalf("DecisionCIPolicyOf = %q", got)
	}
	for _, bad := range []string{"bogus", "DISPLAY", " display", "block "} {
		if _, err := Parse([]byte(`{"decision_ci_policy":"` + bad + `"}`)); err == nil {
			t.Fatalf("非法策略 %q 应被 Parse 拒绝", bad)
		}
	}
	// 默认/未设置/nil receiver 回落 display。
	if got := (&Settings{}).DecisionCIPolicyOf(); got != DecisionCIPolicyDefault {
		t.Fatalf("未设置应落 display: %q", got)
	}
	var nilS *Settings
	if got := nilS.DecisionCIPolicyOf(); got != DecisionCIPolicyDefault {
		t.Fatalf("nil 应落 display: %q", got)
	}
	empty, err := Parse([]byte(`{}`))
	if err != nil {
		t.Fatalf("Parse empty: %v", err)
	}
	if !empty.IsZero() {
		t.Fatal("空对象应 IsZero")
	}
}
