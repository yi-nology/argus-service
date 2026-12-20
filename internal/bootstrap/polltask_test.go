package bootstrap

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	oagentworker "github.com/oagentkit/queue/worker"
	"github.com/oekit/logx"

	"github.com/yi-nology/argus/internal/config"
	"github.com/yi-nology/argus/internal/storage"
)

// TestRunWebhookEnsureLeasedSingleFlight ensure 巡检单飞：他副本持租约 → 跳过
// （跳过路径不触达 SDK——nil SDK 被执行必 panic，存活即证明）；租约空闲 →
// 获取、空清单 ensure 空转不触达 SDK、函数内释放。
func TestRunWebhookEnsureLeasedSingleFlight(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "ensure.db"))
	if err != nil {
		t.Fatalf("打开 store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	ctx := context.Background()
	sys := &System{}
	cfg := &config.Config{EnsureWebhook: true, PublicURL: "http://x"}
	if ok, aerr := st.TryAcquire(ctx, webhookEnsureLeaseKey, "other-holder", ensureLeaseTTL); aerr != nil || !ok {
		t.Fatalf("预占租约: ok=%v err=%v", ok, aerr)
	}
	runWebhookEnsureLeased(ctx, st, sys, cfg, logx.Nop(), "inst-a", nil) // 跳过路径：nil SDK 安全
	if err := st.Release(ctx, webhookEnsureLeaseKey, "other-holder"); err != nil {
		t.Fatalf("释放预占租约: %v", err)
	}
	// 空清单 → ensure 空转不触达 SDK；租约在函数内获取并释放
	runWebhookEnsureLeased(ctx, st, sys, cfg, logx.Nop(), "inst-a", nil)
	if ok, aerr := st.TryAcquire(ctx, webhookEnsureLeaseKey, "after-verify", ensureLeaseTTL); aerr != nil || !ok {
		t.Fatalf("巡检后租约应已释放: ok=%v err=%v", ok, aerr)
	}
	_ = st.Release(ctx, webhookEnsureLeaseKey, "after-verify")
}

// TestStartPollTaskGate 总闸：PollInterval<=0 不创建调度器（等价旧实现不拉
// ticker）；nil store/SDK 安全——门控失效会 panic。
func TestStartPollTaskGate(t *testing.T) {
	startPollTask(context.Background(), &System{}, nil, &config.Config{}, nil,
		logx.Nop(), &oagentworker.LeaderElector{})
}

// TestStartPollTaskSchedules 轮询形态装配：调度器注册并触发（零值 elector
// IsLeader=false → 每轮门控早退；空清单/nil SDK 安全——污染即 panic）。
func TestStartPollTaskSchedules(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "poll.db"))
	if err != nil {
		t.Fatalf("打开 store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	startPollTask(ctx, &System{}, st,
		&config.Config{PollInterval: 50 * time.Millisecond}, nil, logx.Nop(),
		&oagentworker.LeaderElector{})
	time.Sleep(120 * time.Millisecond) // 覆盖至少两轮 cron 触发 + 门控路径
}
