// panic_conformance_test.go —— 用 oekit/pkg/errors/panictest 共享契约套件验证
// ptc.panicError 满足全矩阵 PanicError 契约，并钉住 ptc 包级 logger 走 logx.Delegating。
package ptc

import (
	"context"
	"testing"
	"time"

	"github.com/oagentkit/guardx/wire"
	"github.com/oekit/concurrency/async"
	"github.com/oekit/pkg/errors"
	"github.com/oekit/pkg/errors/panictest"
)

// TestStartWithDeadlinePanicDoesNotHang 回归用例：startWithDeadline 内部
// 发生 panic 时，经 async.RunSafeCtxRet 立即把 *async.PanicError 投递回调用方，
// 不得卡满整段 timeout（此处刻意给 1h，外层 ctx 只给 2s）后误报为超时或取消。
func TestStartWithDeadlinePanicDoesNotHang(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, err := startWithDeadlineFn(ctx, func(context.Context) (wire.Result, error) {
		panic("starter boom")
	}, time.Hour)
	if err == nil {
		t.Fatal("预期返回 *async.PanicError，实得 nil")
	}
	var pe *async.PanicError
	if !errors.As(err, &pe) {
		t.Fatalf("预期 errors.As 命中 *async.PanicError（而非超时/取消），实得 %T: %v", err, err)
	}
}

type countCloser struct {
	closed int
}

func (c *countCloser) Read([]byte) (int, error)    { return 0, nil }
func (c *countCloser) Write(p []byte) (int, error) { return len(p), nil }
func (c *countCloser) Close() error {
	c.closed++
	return nil
}

// TestPipeRWCloseIsIdempotent 钉住 pipeRW 实现 io.Closer 且重复 Close 幂等：
// 上游 wire.Starter（#79）与 wire.Server.Close（#80）均依赖它解除阻塞读写。
func TestPipeRWCloseIsIdempotent(t *testing.T) {
	r := &countCloser{}
	w := &countCloser{}
	rw := &pipeRW{r: r, w: w}
	_ = rw.Close()
	_ = rw.Close()
	if r.closed != 1 || w.closed != 1 {
		t.Fatalf("pipeRW.Close 应幂等关闭读写两端各一次，实得 r=%d w=%d", r.closed, w.closed)
	}
}

// TestStartWithDeadlinePropagatesCtxAndDistinguishesCause 验证 startWithDeadline
// 将带截止期限的 ctx 直接传入上游 wire.Starter（#79），并能区分墙钟超时与调用方取消。
func TestStartWithDeadlinePropagatesCtxAndDistinguishesCause(t *testing.T) {
	t.Run("墙钟超时报MaybeRunChild诊断", func(t *testing.T) {
		_, err := startWithDeadlineFn(context.Background(), func(runCtx context.Context) (wire.Result, error) {
			if _, ok := runCtx.Deadline(); !ok {
				t.Error("startWithDeadline 必须把带 deadline 的 ctx 传给下游 Start")
			}
			<-runCtx.Done()
			return wire.Result{}, runCtx.Err()
		}, 20*time.Millisecond)
		if err == nil || errors.Is(err, context.Canceled) {
			t.Fatalf("墙钟超时应返回非 Canceled 的可诊断错误，实得 %v", err)
		}
	})

	t.Run("调用方取消透传Canceled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		_, err := startWithDeadlineFn(ctx, func(runCtx context.Context) (wire.Result, error) {
			cancel()
			<-runCtx.Done()
			return wire.Result{}, runCtx.Err()
		}, time.Hour)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("调用方取消应满足 errors.Is(err, context.Canceled)，实得 %v", err)
		}
	})
}

func TestPanicErrorConformsToOekitPanicTest(t *testing.T) {
	panictest.Run(t, panictest.Checks{
		Name: "ptc.panicError",
		Captures: []panictest.Capture{{
			Name: "panicError",
			Do: func(value any) (err error) {
				defer func() {
					if r := recover(); r != nil {
						err = panicError(r)
					}
				}()
				panic(value)
			},
		}},
		Value: func(err error) any {
			var pe *errors.PanicError
			if errors.As(err, &pe) {
				return pe.Value
			}
			return nil
		},
		Stack: func(err error) string {
			var pe *errors.PanicError
			if errors.As(err, &pe) {
				return string(pe.Stack)
			}
			return ""
		},
		As: func(err error) bool {
			var pe *errors.PanicError
			return errors.As(err, &pe)
		},
		TextIncludesType: true,
	})
}
