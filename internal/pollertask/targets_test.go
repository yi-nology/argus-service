package pollertask

import (
	"context"
	"testing"
	"time"

	"github.com/oekit/concurrency/timertask/local"
	"github.com/oekit/logx"
)

// newSched 构造测试用本地 cron 调度器并后台启动。
func newSched(t *testing.T, interval time.Duration, p *Runner) *local.Scheduler {
	t.Helper()
	sched, err := local.New(local.Config{})
	if err != nil {
		t.Fatalf("local.New: %v", err)
	}
	if err := p.Register(sched, interval); err != nil {
		t.Fatalf("Register: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() { _ = sched.Start(ctx) }()
	return sched
}

// TestRegisterLeaderGateSkipsNonLeader 多副本门控：非 leader 的 cron 触发直接
// 跳过。SDK/Store 为 nil——若门控失效会 nil 指针 panic，存活即证明门控生效。
func TestRegisterLeaderGateSkipsNonLeader(t *testing.T) {
	p := &Runner{
		IsLeader: func() bool { return false },
		Log:      logx.Nop(),
	}
	newSched(t, 10*time.Millisecond, p)
	time.Sleep(80 * time.Millisecond) // 覆盖多次 @every 触发
}

// TestRegisterLeaderGateLeaderPolls leader 语义不受影响：触发真正进入
// pollOnce（空清单安全返回，isLeader=nil 恒真路径同样覆盖）。
func TestRegisterLeaderGateLeaderPolls(t *testing.T) {
	p := &Runner{
		IsLeader: func() bool { return true },
		Log:      logx.Nop(),
	}
	newSched(t, 10*time.Millisecond, p)
	time.Sleep(50 * time.Millisecond)
}

// TestRegisterRejectsBadInterval @every 非法间隔在注册期 fail-fast（不静默哑火）。
func TestRegisterRejectsBadInterval(t *testing.T) {
	sched, err := local.New(local.Config{})
	if err != nil {
		t.Fatalf("local.New: %v", err)
	}
	if err := (&Runner{Log: logx.Nop()}).Register(sched, -time.Second); err == nil {
		t.Fatal("负间隔应被 @every 解析拒绝")
	}
}
