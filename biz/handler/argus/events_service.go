// events_service.go GET /events SSE 任务进度流（v3.1；🔒 复用 Bearer 鉴权；v6.3.0 起路由由 IDL 声明，本文件为 hz 保留区手写体）。
// 数据源 = oagentprogress.Bus[Event]（service 发布 created，runner 发布 running/finished）。
// 流式写入走 ekit hertz.NewStream（底层 hertzsse.Writer：自动设头、逐事件 flush、
// 断连时写失败返回 error 自然退出，消灭 io.Pipe + 手拼帧 + 专用 goroutine）。
//
// R5 收编（2026-12-11）：游标回放内核改用 oekit/pkg/sse——
//   - 事件 ID = event_outbox 单调行号（OutboxID），实时帧写 SSE `id:`；
//   - 重连带 Last-Event-ID 时按游标回放 outbox 窗口（状态事件；agent.delta
//     流式增量不回放）；
//   - 游标判定/去重/回放全走 pkgsse.ParseCursor / ReplaySince / Cursor，
//     不再手写去重环（EventSeen 已删除）。
package argus

import (
	"context"
	"encoding/json"
	"strconv"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/protocol/consts"
	hertzsse "github.com/oekit/hertz/sse"
	mw "github.com/oekit/middleware"
	pkgsse "github.com/oekit/pkg/sse"

	"github.com/yi-nology/argus/internal/obs"
	"github.com/yi-nology/argus/internal/progress"
	"github.com/yi-nology/argus/internal/storage"
	"github.com/yi-nology/argus/internal/tenant"
)

// sseKeepalive 心跳间隔单源 oekit/pkg/sse（15s：低于常见反代 30~60s 空闲读超时）。
const sseKeepalive = pkgsse.DefaultHeartbeat

// sseReplayPageSize / sseReplayMaxEvents 断线回放窗口：分页 200 行/批，单次
// 连接最多回放 2000 条状态事件（≈ 数 MB JSON）。超出部分由后续实时帧继续，
// 客户端游标不倒退；更老的历史不再补，避免长连接建立时被一次昂贵的全量
// 回放拖死。
const (
	sseReplayPageSize  = 200
	sseReplayMaxEvents = 2000
)

// Events SSE 流：task.created / task.running / task.finished（JSON in data:）。
// @router /events [GET]
func Events(ctx context.Context, c *app.RequestContext) {
	if !ensureSvc(c) {
		return
	}
	if Svc.Bus == nil {
		mw.ErrorResp(c, consts.StatusServiceUnavailable, "event bus not ready")
		return
	}
	// 游标判定单源 pkgsse（空=0=无游标；非法=400 fail-closed，静默按 0 全量
	// 回放会放大成一次昂贵的误回放）。
	cursor, ok := pkgsse.ParseCursor(string(c.GetHeader("Last-Event-ID")))
	if !ok {
		mw.ErrorResp(c, consts.StatusBadRequest, "Last-Event-ID 必须是无符号整数")
		return
	}

	ch, cancel := Svc.Bus.Subscribe(ctx)
	defer cancel()
	obs.AddSSEConnections(1)
	defer obs.AddSSEConnections(-1)
	dropped0 := Svc.Bus.Dropped()
	defer func() {
		// 连接期丢弃增量 > 0：该客户端曾积压（进度条停在中间态可归因）
		if d := Svc.Bus.Dropped() - dropped0; d > 0 && Svc.Log != nil {
			Svc.Log.Warn("argus.events.dropped", "drops", d)
		}
	}()

	// 回放起点：
	//   - 无游标（首次连接）：从现在开始，不回放历史（SSE 实时面语义）；
	//   - 游标越界（outbox 被重建/跨环境游标）：收敛到现在，防止实时帧因
	//     ID 低于游标被 Cursor 永久跳过；
	//   - 合法历史游标：按 Last-Event-ID 回放缺口。
	after, replay := sseReplayStart(ctx, Svc.Store, cursor)

	c.Header("Connection", "keep-alive")
	c.Header("X-Accel-Buffering", "no") // Nginx 反代不缓冲（Content-Type/Cache-Control 由 sse.Writer 设置）

	s := hertzsse.NewStream(c)
	defer func() { _ = s.Close() }() // 关闭错误对客户端不可见（连接已在断开路径上）
	_ = s.KeepAlive()                // 连接即注释行探测（SSE 规范：冒号开头为注释，客户端忽略）

	// 订阅已先于回放建立（上方 Subscribe）：缝隙归零，重叠帧由 Cursor 幂等跳帧。
	cur := pkgsse.NewCursor(after)
	if replay {
		backlog, replayCur := pkgsse.ReplaySince(ctx, after, sseReplayOutbox(Svc.Store, Svc.AuthorizeEvent))
		cur = replayCur
		for _, e := range backlog {
			if err := s.SendRaw(strconv.FormatUint(e.ID, 10), e.Type, []byte(e.Data)); err != nil {
				return // 写失败=客户端断开
			}
		}
	}

	keepalive := time.NewTicker(sseKeepalive)
	defer keepalive.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-keepalive.C:
			if err := s.KeepAlive(); err != nil {
				return // 客户端断连：写失败即退出
			}
		case ev, ok := <-ch:
			if !ok {
				return
			}
			// v6.7.0 P0-02：token 仓库约束外的事件不下发（Authorizer SSE 出口）
			if !Svc.AuthorizeEvent(ctx, ev.Platform, ev.Owner, ev.Repo, ev.Tenant) {
				continue
			}
			// #67：agent.delta 的 reasoning 相位按授权面过滤（默认仅 admin 档
			// 可订阅内部推理增量；普通只读 token 收不到）。
			if ev.Type == progress.EventAgentDelta {
				if !Svc.AuthorizeDeltaPhase(ctx, ev.AgentPhase) {
					continue
				}
				// 流式增量 live-only：不写 id、不推进游标（重连不回放）。
				if err := s.Send(ev.Type, ev); err != nil {
					return
				}
				continue
			}
			// 落库失败的降级事件无 OutboxID：仍下发但不产生游标（下次重连
			// 从更早的合法游标回放，不会因它跳过后续事件）。
			if ev.OutboxID == 0 {
				if err := s.Send(ev.Type, ev); err != nil {
					return
				}
				continue
			}
			frame := pkgsse.Event{ID: ev.OutboxID, Type: ev.Type}
			if !cur.Accept(frame) {
				continue // 订阅/回放重叠或乱序：同 ID 只写一次
			}
			payload, merr := json.Marshal(ev)
			if merr != nil {
				continue
			}
			if err := s.SendRaw(strconv.FormatUint(frame.ID, 10), ev.Type, payload); err != nil {
				return
			}
		}
	}
}

// sseReplayStart 计算回放起点与是否回放。
func sseReplayStart(ctx context.Context, store *storage.Store, cursor uint64) (uint64, bool) {
	if store == nil || cursor == 0 {
		// 无 outbox 面 / 首次连接：不回放历史，游标从 0 起接受实时帧。
		// 不能收敛到「当前最大 ID」：订阅已先建立，若在订阅与取基线之间落库
		// 的事件被 fanout 实时发布，其 ID ≤ 基线会被 Cursor 永久跳过。
		// fanout 只发布启动基线之后的新行，不存在「历史回灌」问题。
		return 0, false
	}
	maxID, err := store.MaxOutboxID(tenant.WithoutScope(ctx))
	if err != nil || maxID <= 0 {
		// 取基线失败/空 outbox：游标归零（宁可接受全部实时帧，也不让
		// Cursor 因历史游标高于新事件 ID 而永久跳帧）。
		return 0, false
	}
	if cursor > uint64(maxID) {
		return uint64(maxID), false // 越界游标（outbox 重建/跨环境）：收敛到现在
	}
	return cursor, true
}

// sseReplayOutbox 游标回放取数面：按 outbox ID 升序分页，过滤 agent.delta
// （流式增量无回放价值）与当前 token 无权可见的事件；每事件转 pkgsse.Event
// （ID=行号、Data=事件 JSON），去重/乱序防守交给 ReplaySince。
//
// pkg v0.86 起 ReplaySince 的 ReplayFunc 统一为 ctx 感知签名：这里直接用
// 回调收到的 ctx 做 DB 取消与 authz 判定（不再闭包捕获请求 ctx），客户端
// 断开后分页回放会随 ctx 取消及时收手。
func sseReplayOutbox(store *storage.Store,
	authz func(context.Context, string, string, string, string) bool) pkgsse.ReplayFunc {
	return func(ctx context.Context, after uint64) []pkgsse.Event {
		if store == nil || ctx.Err() != nil {
			return nil
		}
		// 回放是跨租户取数面（SSE 客户端可能属于任何租户），按消费者过滤在
		// authz，不在取数面（与 fanout 的 WithoutScope 同口径）。
		readCtx := tenant.WithoutScope(ctx)
		out := make([]pkgsse.Event, 0, sseReplayPageSize)
		afterID := int64(after)
		for pages := 0; pages < sseReplayMaxEvents/sseReplayPageSize+1; pages++ {
			if ctx.Err() != nil {
				break
			}
			rows, err := store.ListOutboxEvents(readCtx, afterID, sseReplayPageSize)
			if err != nil {
				break
			}
			for _, r := range rows {
				afterID = r.ID
				if r.Event.Type == progress.EventAgentDelta {
					continue
				}
				if !authz(ctx, r.Event.Platform, r.Event.Owner, r.Event.Repo, r.Event.Tenant) {
					continue
				}
				payload, merr := json.Marshal(r.Event)
				if merr != nil {
					continue
				}
				out = append(out, pkgsse.Event{ID: uint64(r.ID), Type: r.Event.Type, Data: string(payload)})
				if len(out) >= sseReplayMaxEvents {
					return out
				}
			}
			if len(rows) < sseReplayPageSize {
				break
			}
		}
		return out
	}
}
