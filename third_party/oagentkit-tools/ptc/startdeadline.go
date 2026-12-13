package ptc

import (
	"context"
	"time"

	"github.com/oagentkit/guardx/wire"
	"github.com/oekit/concurrency/async"
	"github.com/oekit/pkg/errors"
)

// errStartTimeout 用于区分「墙钟预算到期（子进程未回结果）」与「外层 ctx 取消/自身超时」。
var errStartTimeout = errors.New("ptc: subprocess start timeout")

// startWithDeadline 在**有限期限**内等子进程的结果。
//
// # 对齐上游 guardx/wire v0.30.1（#79/#102）
//
// 早期 guardx/wire 的 Starter.Start 忽略 ctx，本文件曾在外层套 goroutine +
// context.Background() 兜底；如今上游已实现完整 ctx 取消与 io.Closer 关连接
// 解阻塞（#79）：Start 收到带期限的 startCtx 后，一旦到期/取消会主动关闭
// pipeRW，既即时解除阻塞中的 WriteFrame/ReadFrame、回收内部协程（零泄漏），
// 又通过管道 EOF 通知子侧终止。
//
// 本函数在此之上保留三条编排层语义：
//  1. 永远施加有限的墙钟预算（timeout <= 0 时兜底 DefaultTimeout），并与调用方
//     ctx 的 deadline / cancel 自然取较早者；
//  2. 借助 context.WithTimeoutCause 精确区分「子进程未回结果（墙钟超时，直指
//     宿主是否忘了调 ptc.MaybeRunChild）」与「调用方主动取消/外层先到期」；
//  3. 经 async.RunSafeCtxRet 隔离潜在 panic，立即返回 *async.PanicError，
//     不让异常被吞或错报为超时。
func startWithDeadline(ctx context.Context, starter *wire.Starter, start wire.Start, timeout time.Duration) (wire.Result, error) {
	return startWithDeadlineFn(ctx, func(runCtx context.Context) (wire.Result, error) {
		return starter.Start(runCtx, start)
	}, timeout)
}

func startWithDeadlineFn(ctx context.Context, call func(context.Context) (wire.Result, error), timeout time.Duration) (wire.Result, error) {
	limit := timeout
	if limit <= 0 {
		// 没有期限就等于放任子进程无限挂起——不接。
		limit = DefaultTimeout
	}

	// 先看 ctx 是不是已经取消了（不该再进入写帧/等结果）。
	if err := ctx.Err(); err != nil {
		return wire.Result{}, errors.Wrap(err, "等子进程结果前调用方已取消")
	}

	// WithTimeoutCause 让「本层墙钟到期（errStartTimeout）」与「外层 ctx 取消/自身先到期」
	// 通过 context.Cause(startCtx) 精确可辨；外层 ctx 的取消/更早期限仍优先触发。
	startCtx, cancel := context.WithTimeoutCause(ctx, limit, errStartTimeout)
	defer cancel()

	res, err := async.RunSafeCtxRet(startCtx, call)
	if err == nil {
		return res, nil
	}
	var pe *async.PanicError
	if errors.As(err, &pe) {
		return wire.Result{}, err
	}
	if errors.Is(context.Cause(startCtx), errStartTimeout) {
		return wire.Result{}, errors.New("wire: 等子进程结果超时——子进程未回报结果且未结束（宿主是否忘了在 main 里调 ptc.MaybeRunChild()？）")
	}
	if cerr := ctx.Err(); cerr != nil {
		return wire.Result{}, errors.Wrap(cerr, "等子进程结果时调用方取消")
	}
	return wire.Result{}, err
}
