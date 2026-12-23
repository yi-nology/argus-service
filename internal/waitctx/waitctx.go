// Package waitctx 轮询等待的单源：`select { <-ctx.Done / <-time.After(d) }`
// 形态此前在 copilot poll / A2A 轮询 / 迁移租约与 marker 等待等处各手抄一份。
// 统一语义：先到者胜；ctx 取消/超时返回 ctx.Err()（调用方原样透传或包装），
// 到期返回 nil。零依赖。
package waitctx

import (
	"context"
	"time"

	"github.com/oekit/pkg/timex"
)

// Sleep 等待 d 或 ctx 结束，先到者返回。
//
// 与 time.After 的差别：timer 停止后立即释放（长轮询循环不再按迭代堆 timer）。
// 返回 ctx.Err()（非 nil = 被取消/超时），nil = 正常到期。
// 实现委托 oekit/pkg/timex.SleepContext（timer+Stop+select 单源；d<=0 直接
// 返回 nil，ctx 为 nil 按 Background 处理）。
func Sleep(ctx context.Context, d time.Duration) error {
	return timex.SleepContext(ctx, d)
}
