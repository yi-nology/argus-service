// service_eventfanout.go —— 事件 Outbox fanout 环（v6.9.0 P1-05，#10）：
// 每实例一个轮询协程，按 outbox ID 单序把新行发布到本地 Bus（R5 收编后状态
// 事件唯一发布路径——SSE 游标回放要求每个连接的事件 ID 严格递增）。跨实例
// 事件经此送达；本实例发布点的 agent.delta 已本地直发，按 InstanceID 跳过。
// SSE handler 语义不变（Bus 订阅 + AuthorizeEvent 按仓过滤）。

package service

import (
	"context"
	"time"
)

// outboxFanoutInterval 轮询间隔：跨实例事件延迟上界 ≈ interval + Bus 广播即时。
// 500ms 已低于 SSE keepalive（15s）粒度；本地状态事件由 progress.SignalWake
// 即时唤醒，不等本 ticker。
const outboxFanoutInterval = 500 * time.Millisecond

// outboxRetention outbox 行保留期（观测面数据）：fanout 消化后仅审计价值。
const outboxRetention = 24 * time.Hour

// outboxDeltaRetention agent.delta 行的独立保留期（#67：delta 参与跨实例
// fanout 后体量远大于状态事件，价值只在流式窗口内——1h 足够 fanout 消化）。
const outboxDeltaRetention = time.Hour

// StartOutboxFanout 启动事件回灌环（bootstrap 装配；ctx 取消即退出，停机排水
// 无需显式等待——轮询协程无在途外部副作用）。nil Bus/Store 安全（测试栈）。
func (s *Service) StartOutboxFanout(ctx context.Context) { startOutboxFanout(s, ctx) }
