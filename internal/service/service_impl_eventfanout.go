// service_impl_eventfanout.go —— Service 方法体的包级实现（转发壳见原文件）。

package service

import (
	"context"
	"time"

	"github.com/oekit/concurrency/async"

	"github.com/yi-nology/argus/internal/progress"
	"github.com/yi-nology/argus/internal/tenant"
)

// startOutboxFanout 的包级实现（R5 收编）：
//   - 状态事件（task.created/running/stage/finished、comment.replied…）由本环
//     **单序发布**到本地 Bus——发布点只落 outbox，不再本地直发。这样每个 SSE
//     连接看到的事件 ID 严格递增，`oekit/pkg/sse` 的游标回放（Last-Event-ID）
//     才有意义；本地送达延迟由落库后的 progress.SignalWake 压到毫秒级。
//   - agent.delta 仍由发布点本地直发（流式增量不能等轮询）；本环按
//     OutboxRow.InstanceID 跳过本实例自己的 delta 行，跨实例 delta 照常回灌。
//     单序 + 实例归属跳行取代了 v6.12 的 EventSeen 手写去重环（已删除）。
func startOutboxFanout(s *Service, ctx context.Context) {
	if s.Bus == nil || s.Store == nil {
		return
	}
	// fanout 是跨租户分发机制：本实例的 SSE 客户端可能属于任何租户，事件谓词
	// 必须显式 WithoutScope（#109c——否则租户回调注入 default 谓词，非 default
	// 租户事件永不 fanout、其 outbox 行也永不清理：两个潜伏的多租户正确性
	// 缺陷）。按消费者过滤在 SSE authz 层，不在分发层。
	fanoutCtx := tenant.WithoutScope(ctx)
	// 基线游标：从"现在"开始，不重播历史（重启不回放旧事件——SSE 是实时面；
	// 客户端断线重连的回放走 /events 的 Last-Event-ID，不依赖本环）。
	lastID, err := s.Store.MaxOutboxID(fanoutCtx)
	if err != nil {
		s.log().Warn("argus.events.fanout_baseline_failed", "error", err.Error())
		lastID = 0
	}
	self := s.Store.InstanceID()

	poll := func() {
		// 每轮最多追 10 批（2000 行）：突发后尽快追平，同时避免长时间占用写锁。
		for batch := 0; batch < 10; batch++ {
			rows, lerr := s.Store.ListOutboxEvents(fanoutCtx, lastID, 200)
			if lerr != nil {
				s.log().Warn("argus.events.fanout_poll_failed", "error", lerr.Error())
				return
			}
			for _, r := range rows {
				if r.ID > lastID {
					lastID = r.ID
				}
				if r.Event.ID == "" {
					continue // 坏行（事件 ID 缺失）
				}
				isDelta := r.Event.Type == progress.EventAgentDelta
				if isDelta && r.InstanceID == self {
					continue // 本实例发布点已本地直发（流式增量快路径）
				}
				if !isDelta {
					// SSE `id:` 游标 = outbox 单调行号；delta 不参与游标。
					r.Event.OutboxID = uint64(r.ID)
				}
				s.Bus.Publish(r.Event)
			}
			if len(rows) < 200 {
				return
			}
		}
	}

	// async.GoSafe（B3）：panic 转留痕不进程死；闭包捕获 ctx，取消语义不变。
	async.GoSafeLabeled("argus.service.eventfanout", func() {
		prune := time.NewTicker(time.Hour)
		defer prune.Stop()
		t := time.NewTicker(outboxFanoutInterval)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-progress.Wake:
				poll() // 发布点落库即唤醒：本地状态事件不等 500ms ticker
			case <-prune.C:
				if n, err := s.Store.PruneOutboxEvents(fanoutCtx, time.Now().Add(-outboxRetention)); err != nil {
					s.log().Warn("argus.events.outbox_prune_failed", "error", err.Error())
				} else if n > 0 {
					s.log().Info("argus.events.outbox_pruned", "removed", n)
				}
				// #67：agent.delta 行独立短保留期（体量远大于状态事件，价值只在
				// 流式窗口内——1h 足够跨实例 fanout 消化），防 outbox 膨胀。
				if n, err := s.Store.PruneDeltaOutboxEvents(fanoutCtx, time.Now().Add(-outboxDeltaRetention)); err != nil {
					s.log().Warn("argus.events.outbox_delta_prune_failed", "error", err.Error())
				} else if n > 0 {
					s.log().Info("argus.events.outbox_delta_pruned", "removed", n)
				}
			case <-t.C:
				poll() // 兜底轮询：唤醒信号丢失/跨实例事件
			}
		}
	})
	s.log().Info("argus.events.fanout_started", "baseline_id", lastID, "interval", outboxFanoutInterval.String())
}
