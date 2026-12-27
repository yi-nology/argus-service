// service_task_handoff.go —— V14-b 主动接管（#346）服务面。
//
// 接管语义：控制面显式把 running 任务的执行归属交给别的副本（不等心跳
// staleAfter 被动复位）。权限走业务裁定档 canDecide（平台管理与裁定物理分离），
// 仓库维度走 taskVisible（与任务读面同口径，platform=local 无仓语义任务放行）。
// 审计三面同事实：control_plane_audits（经 s.audit）+ 结构化日志 + 任务 artifacts
// （handoff_from/to/epoch 由存储层事务写入）。
package service

import (
	"context"
	"errors"
	"net/http"
	"strings"

	argus "github.com/yi-nology/argus/biz/model/argus"
	"github.com/yi-nology/argus/internal/storage"
)

// HandoffTask 主动接管任务（#346）：任务回 pending、执行租约 epoch+1、旧执行体
// 下次续约/围栏点被拒即优雅退场。400 任务 ID 缺失 / 403 权限或跨仓 /
// 404 任务不存在 / 409 任务当前状态不可接管。
func (s *Service) HandoffTask(ctx context.Context, taskID, to, reason string) (*argus.TaskHandoffResponse, int) {
	return handoffTask(s, ctx, taskID, to, reason)
}

// handoffTask 的包级实现（转发壳见 HandoffTask）。
func handoffTask(s *Service, ctx context.Context, taskID, to, reason string) (*argus.TaskHandoffResponse, int) {
	if !canDecide(ctx) {
		return nil, http.StatusForbidden
	}
	taskID = strings.TrimSpace(taskID)
	to = strings.TrimSpace(to)
	reason = strings.TrimSpace(reason)
	if taskID == "" {
		return nil, http.StatusBadRequest
	}
	t, gerr := s.Store.GetTask(ctx, taskID)
	if gerr != nil {
		if errors.Is(gerr, storage.ErrNotFound) {
			return nil, http.StatusNotFound
		}
		return nil, http.StatusInternalServerError
	}
	// 仓库维度：token 带仓库约束时不可跨仓接管（与任务读面 taskVisible 同口径）。
	if !taskVisible(s, ctx, t.Platform, t.Owner, t.Repo) {
		authzDeniedMetric(ctx, "/tasks/:taskId/handoff")
		return nil, http.StatusForbidden
	}
	result, err := s.Store.TaskHandoff(ctx, taskID, to, reason)
	if err != nil {
		switch {
		case errors.Is(err, storage.ErrNotFound):
			return nil, http.StatusNotFound
		case errors.Is(err, storage.ErrTaskNotHandoffable):
			return nil, http.StatusConflict
		default:
			s.log().Error("argus.task.handoff_failed", "task_id", taskID, "error", err.Error())
			return nil, http.StatusInternalServerError
		}
	}
	// 审计留痕（control_plane_audits + 结构化日志）：token 指纹/操作员由 s.audit 注入。
	s.audit(ctx, "task.handoff",
		"task_id", result.TaskID,
		"status", result.Status,
		"handoff_from", result.From,
		"handoff_to", result.To,
		"epoch", result.Epoch,
		"reason", reason)
	from, dest, epoch := result.From, result.To, result.Epoch
	return &argus.TaskHandoffResponse{
		TaskId:      result.TaskID,
		Status:      result.Status,
		HandoffFrom: &from,
		HandoffTo:   &dest,
		Epoch:       &epoch,
	}, http.StatusOK
}
