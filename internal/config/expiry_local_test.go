package config

import (
	"testing"
	"time"
)

// TestParseExpiryLocalDayEnd YYYY-MM-DD 按本地时区当日 23:59:59 截止（此前 UTC 解析
// 在 UTC+8 部署会多活 8 小时）。
func TestParseExpiryLocalDayEnd(t *testing.T) {
	got, err := parseExpiry("2026-12-31")
	if err != nil {
		t.Fatal(err)
	}
	want := time.Date(2026, 12, 31, 23, 59, 59, 0, time.Local)
	if !got.Equal(want) {
		t.Fatalf("parseExpiry = %v, want %v", got, want)
	}
	if _, err := parseExpiry("not-a-date"); err == nil {
		t.Fatal("非法日期应报错")
	}
}
