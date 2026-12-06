package dispatch

import (
	"context"
	"fmt"
	"testing"

	"github.com/oekit/pkg/errors"

	"github.com/yi-nology/argus/internal/plugin"
)

func TestOutcomeStatus(t *testing.T) {
	cases := []struct {
		name string
		out  Outcome
		want plugin.ExecutionStatus
	}{
		{"未执行", Outcome{SkippedReason: "熔断"}, ""},
		{"结果空状态=completed", Outcome{Result: &plugin.Result{}}, plugin.StatusCompleted},
		{"结果显式 partial", Outcome{Result: &plugin.Result{Status: plugin.StatusPartial}}, plugin.StatusPartial},
		{"typed error", Outcome{Err: plugin.NewExecutionError(plugin.StatusTimeout, errors.New("x"))}, plugin.StatusTimeout},
		{"context 取消", Outcome{Err: fmt.Errorf("wrap: %w", context.Canceled)}, plugin.StatusCancelled},
		{"普通错误", Outcome{Err: errors.New("boom")}, plugin.StatusFailed},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := c.out.Status(); got != c.want {
				t.Fatalf("Status()=%q，期望 %q", got, c.want)
			}
		})
	}
}
