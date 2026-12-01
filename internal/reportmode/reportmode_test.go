// reportmode_test.go —— 词表与裁决链测试（#137）。
package reportmode

import "testing"

func TestIsValid(t *testing.T) {
	for _, v := range Keys() {
		if !IsValid(v) {
			t.Fatalf("词表值 %q 判非法", v)
		}
	}
	for _, bad := range []string{"", "SIMPLE", "simplex", "detailed ", "决策"} {
		if IsValid(bad) {
			t.Fatalf("非法值 %q 判合法", bad)
		}
	}
}

func TestResolve(t *testing.T) {
	cases := []struct {
		name      string
		repo, svc string
		want      string
	}{
		{"仓优先", Both, "", Both},
		{"仓覆盖 env", Simple, Detailed, Simple},
		{"env 兜底", "", Detailed, Detailed},
		{"仓非法回退 env", "bogus", Both, Both},
		{"都非法回缺省", "bogus", "", Default},
		{"都空回缺省", "", "", Default},
	}
	for _, c := range cases {
		if got := Resolve(c.repo, c.svc); got != c.want {
			t.Fatalf("%s: Resolve(%q,%q)=%q want %q", c.name, c.repo, c.svc, got, c.want)
		}
	}
	if Default != Detailed {
		t.Fatalf("缺省必须是 detailed（升级零漂移），got %q", Default)
	}
}
