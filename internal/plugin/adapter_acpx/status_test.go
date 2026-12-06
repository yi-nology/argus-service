package adapter_acpx

import (
	"testing"

	"github.com/oekit/pkg/errors"

	"github.com/yi-nology/argus/internal/plugin"
)

func TestACPXExecutionErrorStatus(t *testing.T) {
	cause := errors.New("boom")
	cases := map[string]plugin.ExecutionStatus{
		"timeout":  plugin.StatusTimeout,
		"canceled": plugin.StatusCancelled,
		"error":    plugin.StatusFailed,
	}
	for kind, want := range cases {
		err := acpxExecutionError(kind, cause)
		if got := plugin.StatusFromError(err); got != want {
			t.Fatalf("kind=%s 状态 %q，期望 %q", kind, got, want)
		}
		if !errors.Is(err, cause) {
			t.Fatalf("kind=%s 未透传原因", kind)
		}
	}
}
