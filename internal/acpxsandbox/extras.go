// extras.go —— acpx 域执行面扩展（B2-b）：会话续跑与流式事件的透传载体。
//
// 为什么走 ctx 侧信道：Guard.Run → guardx sandbox.Provider.Exec → kernelbackend
// Job → acpx.RunRequest 这条链上的两个中间类型（guardx sandbox.Request、
// kernelbackend.Job）是**领域无关的通用协议**，不携带 SessionID/OnEvent 这类
// acpx 域字段。把它们加进上游协议 = 领域污染（三仓红线：机制协议不感知领域
// 词汇）。ctx 是这两个接口都已携带的执行作用域通道，侧信道只在本包内部收口
// （withExecExtras 注入 → execExtrasFrom 取回），上游类型一字不改。
package acpxsandbox

import (
	"context"

	"github.com/oagentkit/tools/acpx"
)

// execExtras acpx 域扩展字段（仅 SessionID/OnEvent 两项；Sandbox/Env 仍由
// Profile/egress 判据决定，不走这条通道）。
type execExtras struct {
	SessionID string
	OnEvent   func(acpx.Event)
}

type execExtrasKey struct{}

// withExecExtras 把扩展字段挂到 ctx（全空 = 原 ctx 不包装）。
func withExecExtras(ctx context.Context, x execExtras) context.Context {
	if x.SessionID == "" && x.OnEvent == nil {
		return ctx
	}
	return context.WithValue(ctx, execExtrasKey{}, x)
}

// execExtrasFrom 读回扩展字段；未注入返回 ok=false。
func execExtrasFrom(ctx context.Context) (execExtras, bool) {
	x, ok := ctx.Value(execExtrasKey{}).(execExtras)
	return x, ok
}
