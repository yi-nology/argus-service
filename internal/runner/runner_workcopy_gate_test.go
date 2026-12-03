package runner

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/oekit/logx"

	"github.com/yi-nology/argus/internal/config"
	"github.com/yi-nology/argus/internal/plugin"
)

// TestWorkcopyGateShortCircuitsAndDegrades 验证同任务下首次克隆失败后，
// 后续注入点直接短路不再重复克隆退避，且 assembleReport 向 rep.Degraded 写入用户可见降级提示。
func TestWorkcopyGateShortCircuitsAndDegrades(t *testing.T) {
	ctx := withWorkcopyGate(context.Background())
	var calls atomic.Int32
	failFn := func(context.Context) (string, error) {
		calls.Add(1)
		return "", errors.New("git clone failed: authentication failed for https://oauth2:glpat-xxx@git.internal/a/b.git")
	}

	for _, caller := range []string{"ocr", "sast", "codegraph", "impactview", "codesearch"} {
		_, err := ensureWorkcopyWithRetry(ctx, logx.Nop(), caller, failFn)
		if err == nil {
			t.Fatalf("caller %s 期望失败", caller)
		}
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("同任务克隆失败应首次失败即短路，期望底层调用 1 次，实际=%d", got)
	}
	reason, failed := workcopyFailureReason(ctx)
	if !failed || reason == "" {
		t.Fatalf("workcopyFailureReason 应记录失败状态: failed=%v reason=%q", failed, reason)
	}
	if strings.Contains(reason, "glpat-xxx") {
		t.Fatalf("workcopy 失败原因不得包含明文令牌: %q", reason)
	}

	r := &Runner{Cfg: &config.Config{}, Log: logx.Nop()}
	rep := r.assembleReport(ctx, storageTaskStub(), prContextStub(), plugin.Task{},
		workflowOutStub(), nil, &plugin.RepoConfig{}, taskKnobs{})
	joined := strings.Join(rep.Degraded, "\n")
	if !strings.Contains(joined, "源码拉取失败") {
		t.Fatalf("assembleReport 必须在 rep.Degraded 显式提示源码拉取失败降级，got %v", rep.Degraded)
	}
}
