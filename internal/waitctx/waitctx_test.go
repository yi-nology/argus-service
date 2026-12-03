// waitctx_test.go —— Sleep 三态行为钉测试（ctx 取消先到/到期正常/零时长立即）。
package waitctx

import (
	"context"
	"testing"
	"time"
)

func TestSleepExpiresNil(t *testing.T) {
	if err := Sleep(context.Background(), 20*time.Millisecond); err != nil {
		t.Fatalf("正常到期应 nil, got %v", err)
	}
}

func TestSleepCtxCancelledWins(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(10 * time.Millisecond); cancel() }()
	if err := Sleep(ctx, 10*time.Second); err == nil {
		t.Fatal("ctx 取消先到应返回 ctx.Err()")
	}
}

func TestSleepZeroDurationImmediate(t *testing.T) {
	start := time.Now()
	if err := Sleep(context.Background(), 0); err != nil {
		t.Fatalf("零时长应立即 nil, got %v", err)
	}
	if time.Since(start) > time.Second {
		t.Fatal("零时长未立即返回")
	}
}

func TestSleepParentCancelPropagates(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Millisecond)
	defer cancel()
	if err := Sleep(ctx, 10*time.Second); err == nil {
		t.Fatal("父 ctx 超时应透传 ctx.Err()")
	}
}
