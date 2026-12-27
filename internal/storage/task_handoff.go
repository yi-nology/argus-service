// task_handoff.go —— V14-b 主动接管协议存储面（POST /tasks/:taskId/handoff 的落库事务）。
//
// 接管语义（设计稿 §3.2）：控制面显式把执行归属交给别的副本，不等心跳 staleAfter：
//   - exec_leases epoch+1、holder 清空、置接管标记（handoff_from/handoff_at）、到期
//     —— 旧执行体下次续约（holder 条件失配）与围栏点（ExecLeaseHeld 失配）均被拒；
//   - tasks 回 pending（runner_id/heartbeat 清空、exec_epoch 同步为新 epoch）—— 接管方
//     可立即领取重跑；旧执行体的终态写入被 (status, runner_id, exec_epoch) 围栏拒绝，
//     零外部写（不公告、不 webhook、不产生新效果 Intent）；
//   - 任务 artifacts 记 handoff_from/handoff_to/handoff_epoch/handoff_at（接管审计）；
//   - 同事务释放未核销预算预留（与停机回队 RequeueInterruptedTask 同口径）。
//
// 被动接管（staleAfter 复位重领）保留为兜底，语义不变（ResetRunningToPending +
// ClaimNextPending 的 epoch 单调围栏是同一条防线）。
package storage

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ErrTaskNotHandoffable 任务当前状态不接受主动接管（非 running 或无执行租约）。
var ErrTaskNotHandoffable = errors.New("storage: 任务当前状态不可接管")

// 接管审计落任务 artifacts_json 的键（V14-b handoff_from/to/epoch）。
const (
	ArtifactHandoffFrom   = "handoff_from"
	ArtifactHandoffTo     = "handoff_to"
	ArtifactHandoffEpoch  = "handoff_epoch"
	ArtifactHandoffAt     = "handoff_at"
	ArtifactHandoffReason = "handoff_reason"
)

// TaskHandoffResult 一次主动接管的落库事实（服务层据此回执 + 审计）。
type TaskHandoffResult struct {
	TaskID string
	Status string // 交接后任务态（pending，等接管方领取）
	From   string // 原持有者 RunnerID
	To     string // 目标副本提示（空 = 任意副本）
	Epoch  int64  // 交接后的租约 epoch（旧 epoch+1；接管方领取时再 +1）
}

// TaskHandoff 主动接管任务（事务内完成租约易主 + 任务回队 + 审计 artifacts）。
// 任务不存在返回 ErrNotFound；非 running/无租约返回 ErrTaskNotHandoffable。
func (s *Store) TaskHandoff(ctx context.Context, taskID, to, reason string) (TaskHandoffResult, error) {
	return taskHandoff(s, ctx, taskID, to, reason)
}

// taskHandoff 的包级实现（转发壳见 TaskHandoff）。
func taskHandoff(s *Store, ctx context.Context, taskID, to, reason string) (TaskHandoffResult, error) {
	var out TaskHandoffResult
	taskID = strings.TrimSpace(taskID)
	if s == nil || taskID == "" {
		return out, ErrNotFound
	}
	to = strings.TrimSpace(to)
	reason = strings.TrimSpace(reason)
	err := s.withWrite(func() error {
		return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			// 行锁（MySQL/PG）：迟到的领取/终态写入与接管串行；SQLite 由 writeMu 串行。
			lock := func(q *gorm.DB) *gorm.DB {
				if s.isSQLite() {
					return q
				}
				return q.Clauses(clause.Locking{Strength: "UPDATE"})
			}
			var task Task
			if err := lock(tx.Where("id = ?", taskID)).First(&task).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return ErrNotFound
				}
				return err
			}
			if task.Status != StatusRunning {
				return ErrTaskNotHandoffable
			}
			var lease ExecLease
			if err := lock(tx.Where("task_id = ?", taskID)).First(&lease).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return ErrTaskNotHandoffable // 无租约的 running 任务（历史桩）不接管
				}
				return err
			}
			now := time.Now()
			newEpoch := lease.Epoch + 1
			if err := tx.Model(&ExecLease{}).Where("task_id = ?", taskID).Updates(map[string]any{
				"epoch":        newEpoch,
				"holder":       "",
				"expires_at":   now,
				"handoff_from": lease.Holder,
				"handoff_at":   &now,
				"updated_at":   now,
			}).Error; err != nil {
				return err
			}
			arts := DecodeJSONMap(task.ArtifactsJSON)
			if arts == nil {
				arts = map[string]string{}
			}
			arts[ArtifactHandoffFrom] = lease.Holder
			arts[ArtifactHandoffTo] = to
			arts[ArtifactHandoffEpoch] = strconv.FormatInt(newEpoch, 10)
			arts[ArtifactHandoffAt] = now.UTC().Format(time.RFC3339)
			if reason != "" {
				arts[ArtifactHandoffReason] = reason
			}
			artsJSON, merr := json.Marshal(arts)
			if merr != nil {
				return merr
			}
			res := tx.Model(&Task{}).Where("id = ? AND status = ?", taskID, StatusRunning).Updates(map[string]any{
				"status":         StatusPending,
				"runner_id":      "",
				"heartbeat_at":   nil,
				"exec_epoch":     newEpoch,
				"finished_at":    nil,
				"fail_reason":    "",
				"next_retry_at":  nil,
				"artifacts_json": string(artsJSON),
			})
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected == 0 {
				return ErrTaskNotHandoffable // 并发：接管前状态已变
			}
			if err := releaseTaskReservationsDB(tx, []string{taskID}, ReservationReleased, now); err != nil {
				return err
			}
			out = TaskHandoffResult{TaskID: taskID, Status: StatusPending, From: lease.Holder, To: to, Epoch: newEpoch}
			return nil
		})
	})
	if err != nil {
		return TaskHandoffResult{}, err
	}
	return out, nil
}
