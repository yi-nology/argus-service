// tracewiring.go —— 方向C S2 三大件接线（Session/trace/配置分层）的事件面缝。
//
// 阻塞与解法（react.go 注释里那个「为什么不用 NewEmbedded」的正解）：
// NewEmbedded 模板的事件面经 eventbus + observe 异步转发（订阅 goroutine +
// 缓冲 channel），而流式增量与终稿快照必须与 Run 同步有序；trace.Collector
// 虽挂在 observe.Sink 上也能收事件，但那是异步路径（探针都要 waitCond 轮询）。
// FanoutEmitter 把两路收口到 agentloop 的 Publish 同步调用里：
//
//	一级 = 宿主事件面（NewStreamEmitter → 流式收敛器，同步有序语义不变）
//	二级 = trace.Collector.Handle（八问读模型，同步可见，比异步转发更稳）
//
// 于是「同步流式」与「trace 八问」不再二选一——这正是 S2 编排重写可依赖的
// 接缝，也是 NewEmbedded 模板做不到的形态。

package loopadapt

import (
	"context"
	"time"

	"github.com/yi-nology/goagent-kernel/eventbus"
	"github.com/yi-nology/goagent-runtime/agentloop"
	"github.com/yi-nology/goagent-runtime/chat"
	"github.com/yi-nology/goagent-runtime/trace"
)

// fanoutEmitter 事件扇出（见包头注释）。primary 与 collector 至少一个非 nil
// 才有存在意义（两者皆 nil 时调用方应直接传 nil Emitter，保住「观测面关 =
// 模型走 Generate」的开关语义，见 generateOnly）。
type fanoutEmitter struct {
	primary   agentloop.Emitter
	collector *trace.Collector
}

// FanoutEmitter 事件扇出装配：primary 是宿主既有事件面（可 nil），
// collector 是八问读模型（可 nil）。返回值恒非 nil——调用方按「观测面开」
// 处理；只开 trace 不开流式时须搭配 generateOnly 钉回 Generate 分支，
// 否则 agentloop 看到 Emitter 非 nil 会挂 OnDelta，把宿主的非流式回滚
// 开关（DeltaSink nil ⇒ Generate，与旧 DisableStreaming 等价）翻掉。
func FanoutEmitter(primary agentloop.Emitter, collector *trace.Collector) agentloop.Emitter {
	return fanoutEmitter{primary: primary, collector: collector}
}

// Publish 实现 agentloop.Emitter：先喂 collector（同步投影），再转发宿主
// 事件面。顺序即语义——collector 的投影不依赖转发结果，宿主事件面的错误
// 上抛给 agentloop 记 EmitFailed。
func (f fanoutEmitter) Publish(ctx context.Context, sessionID, caseID string, stepID *uint64, typ, level string, payload map[string]any) error {
	if f.collector != nil {
		f.collector.Handle(eventbus.Event{
			SessionID:  sessionID,
			CaseID:     caseID,
			StepID:     stepID,
			Type:       typ,
			Level:      level,
			Payload:    payload,
			OccurredAt: time.Now(),
		})
	}
	if f.primary != nil {
		return f.primary.Publish(ctx, sessionID, caseID, stepID, typ, level, payload)
	}
	return nil
}

// generateOnly 把模型钉回非流式分支：吞掉 OnDelta 再透传请求。
//
// 为什么需要它：agentloop 按「观测面开没开」决定挂不挂 OnDelta（loop.go
// 「挂载条件：有观测面或有联合提交面」），而 eino 适配层按「OnDelta 是否
// nil」决定 Generate 还是 Stream——观测面为 trace 开了，流式开关就得由本
// 层钉回去，否则 DeltaSink nil 的宿主（r3 全程如此）会被顺手翻成流式，
// 丢了「非流式 = 旧 DisableStreaming 回滚开关」这层保护。
//
// 无损依据：trace.Handle 只投影 round/tool/session 四类状态事件，
// content_delta 是纯观测碎片（八问不消费）——OnDelta 被吞不影响八问。
func generateOnly(m chat.Model) chat.Model {
	return generateOnlyModel{inner: m}
}

type generateOnlyModel struct{ inner chat.Model }

// Chat 实现 chat.Model：请求里 OnDelta 置空后透传（模型因此走 Generate）。
func (g generateOnlyModel) Chat(ctx context.Context, req chat.ChatRequest) (chat.ChatResponse, error) {
	req.OnDelta = nil
	return g.inner.Chat(ctx, req)
}
