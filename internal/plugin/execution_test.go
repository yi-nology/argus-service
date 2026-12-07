package plugin

import (
	"context"
	"fmt"
	"testing"

	"github.com/oekit/pkg/errors"
)

func TestExecutionStatusValid(t *testing.T) {
	for _, s := range []ExecutionStatus{
		StatusCompleted, StatusPartial, StatusFailed, StatusTimeout,
		StatusCancelled, StatusUnsupported, StatusUncertain,
	} {
		if !s.Valid() {
			t.Fatalf("%q 应合法", s)
		}
	}
	if ExecutionStatus("done").Valid() {
		t.Fatal("词表外状态被判合法")
	}
	if ExecutionStatus("").Valid() {
		t.Fatal("空状态不应 Valid（由 OrCompleted 解释）")
	}
}

func TestExecutionStatusOrCompleted(t *testing.T) {
	if got := ExecutionStatus("").OrCompleted(); got != StatusCompleted {
		t.Fatalf("空状态应为 completed，得到 %q", got)
	}
	if got := StatusPartial.OrCompleted(); got != StatusPartial {
		t.Fatalf("显式状态被改写：%q", got)
	}
}

func TestIsIncomplete(t *testing.T) {
	cases := map[ExecutionStatus]bool{
		"":                false,
		StatusCompleted:   false,
		StatusPartial:     true,
		StatusFailed:      true,
		StatusTimeout:     true,
		StatusCancelled:   true,
		StatusUnsupported: true,
		StatusUncertain:   true,
	}
	for status, want := range cases {
		if got := IsIncomplete(status); got != want {
			t.Fatalf("IsIncomplete(%q)=%v，期望 %v", status, got, want)
		}
	}
}

func TestWorstStatusOrder(t *testing.T) {
	// failed > timeout > unsupported > cancelled > uncertain > partial > completed
	order := []ExecutionStatus{
		StatusCompleted, StatusPartial, StatusUncertain, StatusCancelled,
		StatusUnsupported, StatusTimeout, StatusFailed,
	}
	for i := 0; i < len(order); i++ {
		for j := 0; j < len(order); j++ {
			want := order[i]
			if j > i {
				want = order[j]
			}
			if got := WorstStatus(order[i], order[j]); got != want {
				t.Fatalf("WorstStatus(%q,%q)=%q，期望 %q", order[i], order[j], got, want)
			}
		}
	}
	if got := WorstStatus("", StatusPartial); got != StatusPartial {
		t.Fatalf("空状态应按 completed 参与聚合，得到 %q", got)
	}
	if got := WorstStatus(ExecutionStatus("bogus"), StatusTimeout); got != ExecutionStatus("bogus") {
		t.Fatalf("词表外状态应按最差返回，得到 %q", got)
	}
}

func TestExecutionError(t *testing.T) {
	cause := errors.New("boom")
	err := NewExecutionError(StatusTimeout, cause)
	if err.Error() != "boom" {
		t.Fatalf("Error() 应透出原因，得到 %q", err.Error())
	}
	if !errors.Is(err, cause) {
		t.Fatal("ExecutionError 未透传原因（errors.Is 失败）")
	}
	if got := StatusFromError(err); got != StatusTimeout {
		t.Fatalf("typed 状态 %q，期望 timeout", got)
	}

	noCause := NewExecutionError(StatusCancelled, nil)
	if noCause == nil || StatusFromError(noCause) != StatusCancelled {
		t.Fatal("nil 原因应补默认错误并保留状态")
	}

	invalid := NewExecutionError(ExecutionStatus("done"), cause)
	if got := StatusFromError(invalid); got != StatusFailed {
		t.Fatalf("词表外状态应按 failed，得到 %q", got)
	}
}

func TestStatusFromError(t *testing.T) {
	if got := StatusFromError(nil); got != "" {
		t.Fatalf("nil 应返回空状态，得到 %q", got)
	}
	if got := StatusFromError(fmt.Errorf("wrap: %w", context.Canceled)); got != StatusCancelled {
		t.Fatalf("context.Canceled 应映射 cancelled，得到 %q", got)
	}
	if got := StatusFromError(context.DeadlineExceeded); got != StatusTimeout {
		t.Fatalf("context.DeadlineExceeded 应映射 timeout，得到 %q", got)
	}
	if got := StatusFromError(errors.New("plain")); got != StatusFailed {
		t.Fatalf("普通错误应映射 failed，得到 %q", got)
	}
	typed := fmt.Errorf("outer: %w", NewExecutionError(StatusUnsupported, errors.New("x")))
	if got := StatusFromError(typed); got != StatusUnsupported {
		t.Fatalf("包装后的 typed 状态应为 unsupported，得到 %q", got)
	}
}

func TestCoverageGap(t *testing.T) {
	var nilCov *Coverage
	if gap, _ := nilCov.Gap(); gap {
		t.Fatal("nil coverage 不应报缺口")
	}
	if gap, why := (&Coverage{FilesTotal: 2, FilesReviewed: 1}).Gap(); !gap || why == "" {
		t.Fatal("reviewed < total 应报缺口")
	}
	if gap, _ := (&Coverage{Truncated: true}).Gap(); !gap {
		t.Fatal("truncated 应报缺口")
	}
	if gap, _ := (&Coverage{FilesTotal: 2, FilesReviewed: 2}).Gap(); gap {
		t.Fatal("完整覆盖不应报缺口")
	}
}
