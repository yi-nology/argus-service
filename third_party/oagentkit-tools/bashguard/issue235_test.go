package bashguard

// 2026-12-11 巡检回归（tools#235）：不可逆表漏登记 pkill——kill/killall 已按
// 「强杀」登记，pkill -9 漏出不可逆档。漏判的代价是命令真跑了。

import "testing"

// TestPkillDestructive pkill 归入不可逆档（与 kill/killall 同款登记）。
func TestPkillDestructive(t *testing.T) {
	cases := []struct {
		cmd         string
		destructive bool
	}{
		{"pkill -9 -f myapp", true},
		{"pkill -9 myapp", true},
		{"pkill -s KILL myapp", true},
		// 非强杀信号（默认 SIGTERM）不在不可逆档——与 kill 的登记口径同。
		{"pkill -f myapp", false},
		{"pkill myapp", false},
	}
	for _, c := range cases {
		d := Analyze(c.cmd, nil)
		if d.Destructive != c.destructive {
			t.Errorf("%q：不可逆应为 %v，实得 %v（原因 %q）",
				c.cmd, c.destructive, d.Destructive, d.DestructiveReason)
		}
	}
}

// TestPkillParityWithKill pkill 与 kill/killall 的判定必须逐形态一致——
// 三者是同一族「按名强杀」，登记纪律断一条就是漏判一条。
func TestPkillParityWithKill(t *testing.T) {
	suffixes := []string{
		"",
		" -9 123",
		" -9 -f myapp",
		" -KILL 123",
		" -s KILL 123",
		" -f myapp",
	}
	for _, s := range suffixes {
		want := Analyze("kill"+s, nil).Destructive
		for _, name := range []string{"kill", "killall", "pkill"} {
			got := Analyze(name+s, nil).Destructive
			if got != want {
				t.Errorf("%q：应与 kill 同档 %v，实得 %v", name+s, want, got)
			}
		}
	}
}
