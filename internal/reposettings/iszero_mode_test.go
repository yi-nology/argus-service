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
