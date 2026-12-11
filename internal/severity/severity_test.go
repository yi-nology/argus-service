package severity

import (
	"errors"
	"sort"
	"testing"
)

func TestVocabOrder(t *testing.T) {
	v := Vocab()
	if len(v) != 4 || v[0] != "low" || v[3] != "critical" {
		t.Fatalf("词表应升序 4 档，got %v", v)
	}
	// 副本防污染：改返回切片不得影响内部
	v[0] = "hacked"
	if Vocab()[0] == "hacked" {
		t.Fatal("Vocab 返回了内部切片")
	}
}

func TestRankAndCompare(t *testing.T) {
	if Rank("critical") != 3 || Rank("low") != 0 {
		t.Fatal("Rank 权重错位")
	}
	if Rank("bogus") != -1 {
		t.Fatal("未知档位应为 -1")
	}
	if Compare("critical", "low") <= 0 {
		t.Fatal("critical 应大于 low")
	}
	// 未知 < 已知最低
	if Compare("bogus", "low") >= 0 {
		t.Fatal("未知档位应低于已知最低档")
	}
}

func TestParse(t *testing.T) {
	if s, err := Parse("high"); err != nil || s != "high" {
		t.Fatalf("合法档位应过: %v %v", s, err)
	}
	if _, err := Parse("HIGH"); err == nil || !errors.Is(err, ErrInvalid) {
		t.Fatalf("大小写敏感应拒: %v", err)
	}
}

func TestFloorPasses(t *testing.T) {
	cases := []struct {
		floor, sev string
		want       bool
	}{
		{"", "low", true},      // 不设限全过
		{"high", "high", true}, // 等档过
		{"high", "critical", true},
		{"high", "medium", false},
		{"high", "bogus", false},    // 未知档位低于已知地板 → 静默
		{"bogus", "critical", true}, // 非法地板 rank=-1 → 全保留（宁展示不静默）
	}
	for _, c := range cases {
		if got := FloorPasses(c.floor, c.sev); got != c.want {
			t.Fatalf("FloorPasses(%q,%q)=%v want %v", c.floor, c.sev, got, c.want)
		}
	}
}

// 防止 sort 直接用字符串序的误用（词表序≠字典序：critical<high 字典序但权重反序）。
func TestVocabNotLexicographic(t *testing.T) {
	v := Vocab()
	sorted := append([]string(nil), v...)
	sort.Strings(sorted)
	if sort.StringsAreSorted(v) {
		t.Fatalf("词表升序恰为字典序会掩盖排序误用，当前词表 %v 排序后 %v", v, sorted)
	}
}
