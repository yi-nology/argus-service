// errcode_test.go —— 错误码表契约测试（D3）。
//
// 码是稳定契约（只增不改不删），这几组测试钉住：映射完整性、HTTP 状态映射、
// 未登记码的 fail-safe 行为。

package errcode

import (
	"testing"

	oekiterrors "github.com/oekit/pkg/errors"
)

// TestErrcodeTableComplete 所有导出常量都必须登记，且整数码唯一。
func TestErrcodeTableComplete(t *testing.T) {
	names := []string{
		TaskNotFound, TaskConflict, TaskKindUnknown, TaskCoordsInvalid, TaskNotCancellable,
		MergeNotEligible, MergeHeadMismatch, MergeOpNotFound, MergeOpStateInvalid,
		PushHeadMismatch, PushNotReady,
		ApprovalRequired, ApprovalNotFound, ApprovalDecided,
		Forbidden, Unauthorized, NotConfigured, RateLimited,
		BudgetExceeded,
		FindingNotFound, FindingAmbiguous, FindingNoMatch,
		WebhookSignatureBad, WebhookPayloadTooLarge, PlatformUnreachable,
	}
	seen := map[int]string{}
	for _, n := range names {
		c := BizCodeOf(n)
		if c == 0 {
			t.Fatalf("错误码 %q 未登记（BizCodeOf 返回 0）", n)
		}
		if prev, dup := seen[c]; dup {
			t.Fatalf("整数码 %d 被 %q 与 %q 重复占用", c, prev, n)
		}
		seen[c] = n
		if got := NameOf(c); got != n {
			t.Fatalf("NameOf(%d) = %q，期望 %q（名字↔整数必须互逆）", c, got, n)
		}
	}
}

// TestErrcodeHTTPStatus 错误码 → HTTP 状态映射。
func TestErrcodeHTTPStatus(t *testing.T) {
	cases := map[string]int{
		Unauthorized:        401,
		NotConfigured:       503, // 与 401 严格区分：服务端没配鉴权
		Forbidden:           403,
		ApprovalRequired:    403,
		BudgetExceeded:      402,
		TaskNotFound:        404,
		TaskConflict:        409,
		MergeHeadMismatch:   409,
		RateLimited:         429,
		PlatformUnreachable: 502,
	}
	for name, want := range cases {
		if got := HTTPStatusOf(name); got != want {
			t.Fatalf("HTTPStatusOf(%q) = %d，期望 %d", name, got, want)
		}
	}
}

// TestErrcodeNew 构造 BizError：登记码给正确 BizCode/HTTPCode；未登记码
// fail-safe 成 500（宁可显式炸出来，也不伪装成 400 误导调用方）。
func TestErrcodeNew(t *testing.T) {
	e := New(MergeHeadMismatch, "head 已变更")
	if e.BizCode != BizCodeOf(MergeHeadMismatch) {
		t.Fatalf("BizCode = %d，期望 %d", e.BizCode, BizCodeOf(MergeHeadMismatch))
	}
	if e.HTTPCode != 409 {
		t.Fatalf("HTTPCode = %d，期望 409", e.HTTPCode)
	}
	if e.Message != "head 已变更" {
		t.Fatalf("Message = %q", e.Message)
	}

	bad := New("no.such.code", "x")
	if bad.BizCode != 500 || bad.HTTPCode != 500 {
		t.Fatalf("未登记码应 fail-safe 成 500，got biz=%d http=%d", bad.BizCode, bad.HTTPCode)
	}

	// NewCause 保留底层错误供日志展开。
	cause := oekiterrors.New("boom")
	ec := NewCause(TaskNotFound, "没这任务", cause)
	if ec.Cause == nil {
		t.Fatal("NewCause 应保留 Cause")
	}
}
