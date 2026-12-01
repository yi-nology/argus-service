package reposettings

import "testing"

// IsZero 必须覆盖 ReportMode（#137）：漏判会让「只配 report_mode」的覆盖行
// 被当成空覆盖 400 拒载——旋钮有值判定的枚举面是新增字段的必改点。
func TestIsZeroCoversReportMode(t *testing.T) {
	mode := "both"
	s := Settings{ReportMode: &mode}
	if s.IsZero() {
		t.Fatal("仅设 report_mode 不应为零值（PUT 会误判空覆盖拒载）")
	}
}

// ReportModeOr 生效值三分支（nil receiver / nil field / 有值）。
func TestReportModeOr(t *testing.T) {
	mode := "simple"
	if got := (*Settings)(nil).ReportModeOr("detailed"); got != "detailed" {
		t.Fatalf("nil receiver: got %q, want detailed", got)
	}
	s := &Settings{}
	if got := s.ReportModeOr("detailed"); got != "detailed" {
		t.Fatalf("nil field: got %q, want detailed", got)
	}
	s.ReportMode = &mode
	if got := s.ReportModeOr("detailed"); got != "simple" {
		t.Fatalf("set: got %q, want simple", got)
	}
}

// Or 族 nil receiver 分支（degenerate 分支防归零）。
func TestOrHelpersNilReceiver(t *testing.T) {
	if got := (*Settings)(nil).TaskTokenBudgetOr(7); got != 7 {
		t.Fatalf("TaskTokenBudgetOr nil: got %d, want 7", got)
	}
	if got := (*Settings)(nil).MaxDiffCharsOr(9); got != 9 {
		t.Fatalf("MaxDiffCharsOr nil: got %d, want 9", got)
	}
}
