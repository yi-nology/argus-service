// Package waitctx 轮询等待的单源：`select { <-ctx.Done / <-time.After(d) }`
// 形态此前在 copilot poll / A2A 轮询 / 迁移租约与 marker 等待等处各手抄一份。
// 统一语义：先到者胜；ctx 取消/超时返回 ctx.Err()（调用方原样透传或包装），
// 到期返回 nil。零依赖。
package waitctx

import (
	"context"
	"time"
)

// Sleep 等待 d 或 ctx 结束，先到者返回。
//
// 与 time.After 的差别：timer 停止后立即释放（长轮询循环不再按迭代堆 timer）。
// 返回 ctx.Err()（非 nil = 被取消/超时），nil = 正常到期。
func Sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
