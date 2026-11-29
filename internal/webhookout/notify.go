// notify.go —— 业务事件 → 出站 webhook 的接线帮助函数（调用点在 runner/service
// 侧，由集成方接上；本文件只提供语义清晰的发射面）。
//
// 全部 fire-and-forget：发布失败只告警，不阻断业务主流程——出站订阅是旁路
// 观测面，订阅面故障不能反过来把任务终态拖下水。去重键取业务身份
// （task.done:t-xxx），同一对象重复发射幂等（账本唯一索引兜底）。

package webhookout

import (
	"context"
	"strconv"

	"github.com/yi-nology/argus/internal/domain"
	"github.com/yi-nology/argus/internal/storage"
)

// TaskEventPayload task.done / task.failed 的载荷契约（订阅方按此解；
// 字段只增不改——wire 契约）。
type TaskEventPayload struct {
	TaskID    string `json:"task_id"`
	Kind      string `json:"kind"`
	Platform  string `json:"platform"`
	Owner     string `json:"owner"`
	Repo      string `json:"repo"`
	Number    string `json:"number"`
	HeadSHA   string `json:"head_sha"`
	EventType string `json:"event_type"`
	Status    string `json:"status"`
	Verdict   string `json:"verdict,omitempty"`
	FailNote  string `json:"fail_reason,omitempty"`
}

// FindingEventPayload finding.created 的载荷契约。
type FindingEventPayload struct {
	TaskID   string `json:"task_id"`
	Platform string `json:"platform"`
	Owner    string `json:"owner"`
	Repo     string `json:"repo"`
	Number   string `json:"number"`
	File     string `json:"file"`
	Line     int    `json:"line"`
	Severity string `json:"severity"`
	Comment  string `json:"comment"`
	By       string `json:"by"`
	FP       string `json:"fp,omitempty"`
}

// ApprovalEventPayload approval.pending 的载荷契约（修复审批票待裁决）。
type ApprovalEventPayload struct {
	TaskID   string `json:"task_id"`
	Platform string `json:"platform"`
	Owner    string `json:"owner"`
	Repo     string `json:"repo"`
	Number   string `json:"number"`
	Pending  int    `json:"pending"`
}

// NotifyTaskDone 任务终态成功（task.done）。任务 ID 即去重键：同一任务重复
// 通知（重试/补发）只投一次。
func NotifyTaskDone(ctx context.Context, t *storage.Task) {
	notify(ctx, EventTaskDone, t.ID, taskPayload(t))
}

// NotifyTaskFailed 任务终态失败（task.failed）。
func NotifyTaskFailed(ctx context.Context, t *storage.Task) {
	notify(ctx, EventTaskFailed, t.ID, taskPayload(t))
}

// NotifyFindingCreated 单条意见产出（finding.created）。去重键 = 任务+指纹
// （零值指纹回落 file:line——指纹是入库后才有的身份，早期发射不能撞键）：
// 同一意见在同一任务里重复发射（重审回放）不重复投。
func NotifyFindingCreated(ctx context.Context, t *storage.Task, f domain.Finding) {
	ident := f.FP
	if ident == "" {
		ident = f.File + ":" + strconv.Itoa(f.Line)
	}
	notify(ctx, EventFindingCreated, t.ID+":"+ident, FindingEventPayload{
		TaskID: t.ID, Platform: t.Platform, Owner: t.Owner, Repo: t.Repo, Number: t.Number,
		File: f.File, Line: f.Line, Severity: f.Severity, Comment: f.Comment, By: f.By, FP: f.FP,
	})
}

// NotifyApprovalPending 修复审批票待裁决（approval.pending）。去重键 = 任务+head：
// 一轮审批（一个 head）只提醒一次（票数进载荷，增量由订阅方对账）；新 head 新轮次
// 照发——此前键只到任务 ID，第二轮的待裁决提醒被幂等账本当重投吞掉（实测缺陷）。
func NotifyApprovalPending(ctx context.Context, t *storage.Task, pending int) {
	notify(ctx, EventApprovalPending, t.ID+":"+t.HeadSHA, ApprovalEventPayload{
		TaskID: t.ID, Platform: t.Platform, Owner: t.Owner, Repo: t.Repo, Number: t.Number,
		Pending: pending,
	})
}

// NotifyEvent 通用发射面（merge.done / push.done 等暂无专用帮助函数的事件）：
// eventKey 由调用方给业务身份，payload 自由。
func NotifyEvent(ctx context.Context, eventType, eventKey string, payload any) {
	b := defaultBus()
	if b == nil {
		return // 未装配（bootstrap 未调 StartRetryLoop）= 出站面未启用
	}
	if err := b.PublishEvent(ctx, eventType, eventKey, payload); err != nil {
		b.log.Warn("argus.webhookout.notify_failed", "event", eventType, "error", err.Error())
	}
}

func notify(ctx context.Context, eventType, eventKey string, payload any) {
	b := defaultBus()
	if b == nil {
		return
	}
	if err := b.PublishEvent(ctx, eventType, eventType+":"+eventKey, payload); err != nil {
		b.log.Warn("argus.webhookout.notify_failed", "event", eventType, "error", err.Error())
	}
}

func taskPayload(t *storage.Task) TaskEventPayload {
	return TaskEventPayload{
		TaskID: t.ID, Kind: t.Kind, Platform: t.Platform, Owner: t.Owner,
		Repo: t.Repo, Number: t.Number, HeadSHA: t.HeadSHA, EventType: t.EventType,
		Status: t.Status, Verdict: t.Verdict, FailNote: t.FailReason,
	}
}
