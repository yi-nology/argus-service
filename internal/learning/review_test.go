// review_test.go —— G5 审阅词表与降噪消费过滤投影（只消费 approved/pending）。
package learning

import "testing"

func TestReviewStateValid(t *testing.T) {
	for _, tc := range []struct {
		state string
		want  bool
	}{
		{ReviewApproved, true}, {ReviewRejected, true},
		{ReviewPending, false}, {"", false}, {"bogus", false},
	} {
		if got := ReviewStateValid(tc.state); got != tc.want {
			t.Fatalf("ReviewStateValid(%q)=%v 想要 %v", tc.state, got, tc.want)
		}
	}
}

// TestFilterConsumable 降噪消费过滤：approved/pending 放行，rejected 剔除，
// 空审阅态按 pending（未裁定）放行。
func TestFilterConsumable(t *testing.T) {
	mk := func(pattern, state string) ReviewedPatternState {
		p := ReviewedPatternState{ReviewState: state}
		p.Pattern = pattern
		return p
	}
	in := []ReviewedPatternState{
		mk("k-approved", ReviewApproved),
		mk("k-pending", ReviewPending),
		mk("k-rejected", ReviewRejected),
		mk("k-empty", ""),
	}
	out := FilterConsumable(in)
	got := map[string]bool{}
	for _, p := range out {
		got[p.Pattern] = true
	}
	for _, want := range []string{"k-approved", "k-pending", "k-empty"} {
		if !got[want] {
			t.Fatalf("%s 应可消费: %+v", want, out)
		}
	}
	if got["k-rejected"] {
		t.Fatalf("rejected 不应可消费: %+v", out)
	}
	if len(out) != 3 {
		t.Fatalf("消费面 %d 条想要 3: %+v", len(out), out)
	}
}

func TestConsumable(t *testing.T) {
	for _, tc := range []struct {
		state string
		want  bool
	}{
		{ReviewPending, true}, {ReviewApproved, true}, {"", true},
		{ReviewRejected, false},
		{"unknown-future", true}, // 未知态保守可消费：否决必须显式
	} {
		if got := Consumable(tc.state); got != tc.want {
			t.Fatalf("Consumable(%q)=%v 想要 %v", tc.state, got, tc.want)
		}
	}
}
