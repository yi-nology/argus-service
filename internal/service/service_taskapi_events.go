// service_taskapi_events.go —— 任务/评论事件广播（自 service_taskapi.go 拆出）。

package service

import (
	"context"
	"github.com/yi-nology/argus/internal/plugin"
	"github.com/yi-nology/argus/internal/progress"
	"github.com/yi-nology/argus/internal/storage"
)

// publishCreated 广播 task.created（nil Bus 安全）+ 落 outbox（P1-05，#10 跨实例
// 分发：所有实例的 fanout 环按行 ID 单序回灌各自本地 Bus）。
func (s *Service) publishCreated(t *storage.Task) { publishCreated(s, t) }

// publishProgress 状态事件只落 outbox（R5 收编）：实例 fanout 环按 outbox ID
// 单序发布到本地 Bus——SSE 游标回放（Last-Event-ID）要求每个连接的事件 ID
// 严格递增；落库后的 SignalWake 保持本地毫秒级送达。落库失败降级为直接 Bus
// 广播（live-only，无游标；观测面不因存储失败而哑掉）。
func (s *Service) publishProgress(ev progress.Event) { publishProgress(s, ev) }

// publishCommentReplied 广播 comment.replied（v3.50.0）：Q&A/意图路由回帖的终态
// 事件——此前评论链路无 Bus 事件，SSE 侧只见任务不见问答，观测口径分裂。
// status: ok=回帖成功 / error=回帖失败或 LLM 失败（nil Bus 安全）。
func (s *Service) publishCommentReplied(ctx context.Context, status, platform, owner, repo, number string) {
	publishCommentReplied(s, ctx, status, platform, owner, repo, number)
}

// publishQADelta 广播 QA ReAct 流式增量（P3 opt-in，ARGUS_REACT_STREAM）。
// 跨实例面由 ARGUS_DELTA_FANOUT 决定（#67，默认开：本地 Bus + Outbox fanout
// 回灌；=0 回滚 live-only）。TaskID 为空（问答不是任务），
// Platform/Owner/Repo/Number 填齐供 PR 过滤。nil Bus 安全。
// publishQADeltaTenant #105 变体：delta 事件带 ctx 租户归属。
func (s *Service) publishQADeltaTenant(ctx context.Context, platform, owner, repo, number string, d plugin.AgentDelta) {
	publishQADelta(s, ctx, platform, owner, repo, number, d)
}
