package tenantpurge

import "testing"

// TestReorderArgs 钉 flag/位置参数重排：两种书写形态都解析出同一顺序
// （43 实弹踩中 `tenantpurge default --dry-run` 被 NArg=2 拒的问题）。
func TestReorderArgs(t *testing.T) {
	cases := []struct {
		name string
		in   []string
		want []string
	}{
		{"flag 在前（标准形态）", []string{"--dry-run", "default"}, []string{"--dry-run", "default"}},
		{"flag 在后（自然书写）", []string{"default", "--dry-run"}, []string{"--dry-run", "default"}},
		{"仅位置参数", []string{"acme"}, []string{"acme"}},
		{"空", nil, nil},
		{"带值形态", []string{"acme", "--dry-run=true"}, []string{"--dry-run=true", "acme"}},
	}
	for _, c := range cases {
		got := reorderArgs(c.in)
		if len(got) != len(c.want) {
			t.Errorf("%s: got %v want %v", c.name, got, c.want)
			continue
		}
		for i := range got {
			if got[i] != c.want[i] {
				t.Errorf("%s: got %v want %v", c.name, got, c.want)
				break
			}
		}
	}
}

// TestRunArgCountUsage 位置参数个数不为 1 → 用法报错退出 2（不开存储）。
func TestRunArgCountUsage(t *testing.T) {
	if code := Run(nil); code != 2 {
		t.Fatalf("无参应 2, got %d", code)
	}
	if code := Run([]string{"a", "b"}); code != 2 {
		t.Fatalf("双位置参数应 2, got %d", code)
	}
}
