package storage

import "testing"

// TestListLimitPoliciesParity 钉住各清单口径与收编前手写分支逐一等价：
// clamp 与 fallback 两种超限语义响应条数不同，不可混用。
func TestListLimitPoliciesParity(t *testing.T) {
	cases := []struct {
		name   string
		policy interface{ NormalizeLimit(int) int }
		in     int
		want   int
	}{
		{"50/200 fallback limit0", listPage50Max200Fallback, 0, 50},
		{"50/200 fallback limit250", listPage50Max200Fallback, 250, 50},
		{"50/200 fallback limit120", listPage50Max200Fallback, 120, 120},
		{"20/100 clamp limit0", listPage20Max100Clamp, 0, 20},
		{"20/100 clamp limit250", listPage20Max100Clamp, 250, 100},
		{"5/50 clamp limit0", listPage5Max50Clamp, 0, 5},
		{"5/50 clamp limit99", listPage5Max50Clamp, 99, 50},
		{"10/20 fallback limit21", listPage10Max20Fallback, 21, 10},
		{"10/20 fallback limit7", listPage10Max20Fallback, 7, 7},
		{"10/50 fallback limit51", listPage10Max50Fallback, 51, 10},
		{"200 unbounded limit0", listPageDefault200Unbounded, 0, 200},
		{"200 unbounded limit500", listPageDefault200Unbounded, 500, 500},
		{"audit clamp limit999", auditListLimit, 999, 200},
		{"audit export limit9999", auditExportListLimit, 9999, 2000},
		{"console audit clamp limit999", consoleAuditListLimit, 999, 199},
		{"active lease clamp limit999", activeLeaseListLimit, 999, 200},
		{"uncertain unbounded limit0", uncertainListLimit, 0, 50},
		{"uncertain unbounded limit900", uncertainListLimit, 900, 900},
	}
	for _, tc := range cases {
		if got := tc.policy.NormalizeLimit(tc.in); got != tc.want {
			t.Errorf("%s: NormalizeLimit(%d)=%d want %d", tc.name, tc.in, got, tc.want)
		}
	}
}
