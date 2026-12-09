// harness_mapping_test.go —— Harness 终态映射与采样用量聚合的单元语义。
package dispatch

import (
	"context"
	"errors"
	"testing"

	"github.com/yi-nology/argus/internal/harness"
	"github.com/yi-nology/argus/internal/plugin"
)

// 终态映射：失败/超时/不支持落 typed error，取消映射 context.Canceled。
func TestHarnessOutcomeStatusMapping(t *testing.T) {
	for _, status := range []plugin.ExecutionStatus{
		plugin.StatusFailed, plugin.StatusTimeout, plugin.StatusUnsupported,
	} {
		_, err := harnessOutcome(harness.Result{Status: status, Error: "boom"})
		if err == nil || plugin.StatusFromError(err) != status {
			t.Fatalf("%s 应映射为 typed error，得到 %v", status, err)
		}
	}
	if _, err := harnessOutcome(harness.Result{Status: plugin.StatusCancelled}); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled 应映射 context.Canceled，得到 %v", err)
	}
	if pr, err := harnessOutcome(harness.Result{
		Status: plugin.StatusPartial,
		Usage:  harness.Usage{Reported: true, InputTokens: 1},
	}); err != nil || pr.Usage == nil {
		t.Fatalf("partial 应保留结果与用量：%+v err=%v", pr, err)
	}
}

// 采样用量只汇总 Reported=true 的样本；全未回报返回 nil（不补零）。
func TestSumSampleUsage(t *testing.T) {
	if got := sumSampleUsage([]plugin.Result{{}, {}}); got != nil {
		t.Fatalf("全未回报应返回 nil：%+v", got)
	}
	got := sumSampleUsage([]plugin.Result{
		{Usage: &plugin.HarnessUsage{Reported: true, InputTokens: 2, OutputTokens: 1}},
		{Usage: &plugin.HarnessUsage{Reported: false, InputTokens: 99}},
	})
	if got == nil || !got.Reported || got.InputTokens != 2 || got.OutputTokens != 1 {
		t.Fatalf("用量汇总失真：%+v", got)
	}
}
