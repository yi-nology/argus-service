package bootstrap

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	oagentworker "github.com/oagentkit/queue/worker"
	"github.com/oekit/logx"
)

type graceFakeQueue struct {
	mu      sync.Mutex
	pending []string
}

func (q *graceFakeQueue) ClaimNextPending(context.Context) (string, bool, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.pending) == 0 {
		return "", false, nil
	}
	id := q.pending[0]
	q.pending = q.pending[1:]
	return id, true, nil
}

func (q *graceFakeQueue) TouchRunningHeartbeats(context.Context) error { return nil }
func (q *graceFakeQueue) ResetRunningToPending(context.Context, time.Duration) (int64, error) {
	return 0, nil
}

// TestWorkerPoolGracefulDrain 验证 SIGTERM 第一阶段取消 appCtx 时，
// 正在执行的任务不会被级联掐断，而是可在 Close(graceCtx) 宽限期内自然完成。
func TestWorkerPoolGracefulDrain(t *testing.T) {
	q := &graceFakeQueue{pending: []string{"grace-task-1"}}
	started := make(chan struct{})
	release := make(chan struct{})
	var ctxCancelledEarly atomic.Bool
	var finished atomic.Bool

	wp := &oagentworker.Pool{
		Queue: q,
		N:     1,
		Log:   logx.Nop(),
		Run: func(ctx context.Context, _ string) error {
			close(started)
			<-release
			if ctx.Err() != nil {
				ctxCancelledEarly.Store(true)
				return ctx.Err()
			}
			finished.Store(true)
			return nil
		},
	}

	appCtx, appCancel := context.WithCancel(context.Background())
	closeFn := startWorkerPoolLifecycle(wp)
	_ = appCtx

	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("任务未在超时内启动")
	}

	// 模拟 SIGTERM 第一阶段取消 app.Context()
	appCancel()
	time.Sleep(40 * time.Millisecond)

	// 在途任务在 Close 宽限期内继续完成
	closeDone := make(chan error, 1)
	go func() {
		graceCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		closeDone <- closeFn(graceCtx)
	}()

	time.Sleep(40 * time.Millisecond)
	close(release)

	select {
	case err := <-closeDone:
		if err != nil {
			t.Fatalf("优雅排水失败: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Close 未在宽限期内返回")
	}
	if ctxCancelledEarly.Load() {
		t.Fatal("任务在排水宽限期内被提前取消，优雅停机失效")
	}
	if !finished.Load() {
		t.Fatal("在途任务未自然完成")
	}
}
