package storage

import (
	"strings"
	"testing"
)

// TestOpenRejectsMalformedDSNBeforeDial 钉住 gormx v0.18+ 构造期 DSN 护栏接入：
// 空 host / 非法 port 在拨号前 fail-fast，不再由驱动悄然归一成本机地址。
func TestOpenRejectsMalformedDSNBeforeDial(t *testing.T) {
	cases := []struct {
		name string
		dsn  string
		want string
	}{
		{"postgres missing host", "postgres:///argus?sslmode=disable", "host is empty"},
		{"postgres bad port", "postgres://u:p@127.0.0.1:0/argus?sslmode=disable", "out of range"},
		{"mysql missing host", "mysql://u:p@tcp()/argus?parseTime=true", "host is empty"},
		{"mysql bad port", "u:p@tcp(127.0.0.1:99999)/argus?parseTime=true", "out of range"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("ARGUS_MIGRATE_MODE", "")
			s, err := Open(tc.dsn)
			if err == nil {
				_ = s.Close()
				t.Fatalf("非法 DSN 应构造期拒绝: %s", tc.dsn)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("错误应含 %q（fail-fast 判据）: %v", tc.want, err)
			}
		})
	}
}
