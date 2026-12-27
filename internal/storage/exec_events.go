// exec_events.go —— V14-d 执行事件持久化与补读（#348）。
//
// harness 的进程内环（defaultMaxEvents=4096）保留为 Watch 实时权威；本表是
// 断连重连 / 换副本 / 进程重启后的补读来源。任务级 seq 单调递增不跳号（跨
// 重试执行连续分配），保留最新 DefaultExecEventsRetention 条（与环同口径），
// 被裁掉的最旧区间由读面以 truncated 哨兵显式暴露（不静默丢）。
package storage

import (
	"context"
	"errors"
	"strings"
	"time"

	"gorm.io/gorm"
)

// DefaultExecEventsRetention 任务执行事件持久化保留条数：与 harness 进程内
// 环 defaultMaxEvents（internal/harness/fromplugin.go）同口径——两处须同步改。
const DefaultExecEventsRetention = 4096

// execEventAppendAttempts 并发追加撞任务内 seq 唯一键时的重试上界。
const execEventAppendAttempts = 3

// errInvalidExecEvent 事件缺任务 ID/类型。
var errInvalidExecEvent = errors.New("storage: 执行事件缺 task_id 或 type")

// ExecEvent 一条持久化执行事件：task_id + seq 复合主键，seq 任务级单调递增
// （从 1 起、不跳号）；payload 为原始事件字节；created_at 为事件发生时刻。
type ExecEvent struct {
	TaskID    string    `gorm:"column:task_id;primaryKey;size:40"`
	Seq       int64     `gorm:"column:seq;primaryKey;autoIncrement:false"`
	TenantID  string    `gorm:"column:tenant_id;size:64;not null;default:default;index"`
	Type      string    `gorm:"column:type;size:32;not null"`
	Payload   []byte    `gorm:"column:payload"`
	CreatedAt time.Time `gorm:"column:created_at;index"`
}

// TableName exec_events。
func (ExecEvent) TableName() string { return "exec_events" }

// AppendExecEvent 追加一条任务执行事件（V14-d，harness publish 同步调用）：
// 同事务分配 seq=MAX(seq)+1、落行并裁掉 seq <= seq-retention 的最旧行。
// 并发撞唯一键时重试分配（至多 execEventAppendAttempts 次）。
func (s *Store) AppendExecEvent(ctx context.Context, taskID, typ string, payload []byte, at time.Time) (int64, error) {
	return appendExecEvent(s, ctx, taskID, typ, payload, at)
}

// appendExecEvent 的包级实现（转发壳见 AppendExecEvent）。
func appendExecEvent(s *Store, ctx context.Context, taskID, typ string, payload []byte, at time.Time) (int64, error) {
	taskID = strings.TrimSpace(taskID)
	typ = strings.TrimSpace(typ)
	if s == nil || taskID == "" || typ == "" {
		return 0, errInvalidExecEvent
	}
	if at.IsZero() {
		at = time.Now()
	}
	at = at.UTC()
	var seq int64
	var lastErr error
	for range execEventAppendAttempts {
		lastErr = s.withWrite(func() error {
			return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
				var maxSeq int64
				if err := tx.Model(&ExecEvent{}).Where("task_id = ?", taskID).
					Select("COALESCE(MAX(seq), 0)").Scan(&maxSeq).Error; err != nil {
					return err
				}
				next := maxSeq + 1
				row := ExecEvent{TaskID: taskID, Seq: next, Type: typ, Payload: copyBytes(payload), CreatedAt: at}
				if err := tx.Create(&row).Error; err != nil {
					return err
				}
				if cutoff := next - DefaultExecEventsRetention; cutoff > 0 {
					if err := tx.Where("task_id = ? AND seq <= ?", taskID, cutoff).
						Delete(&ExecEvent{}).Error; err != nil {
						return err
					}
				}
				seq = next
				return nil
			})
		})
		if lastErr == nil {
			return seq, nil
		}
		if !isDuplicateKeyErr(lastErr) {
			return 0, lastErr
		}
	}
	return 0, lastErr
}

// ExecEventsAfter 读任务执行事件（升序、seq > after，最多 limit 条；limit<=0
// 或超保留上限按 DefaultExecEventsRetention 钳制）。返回 droppedBefore：
// 已被裁剪的最后一条 seq（min(seq)-1；无裁剪 = 0），读面据此发 truncated 哨兵。
func (s *Store) ExecEventsAfter(ctx context.Context, taskID string, after int64, limit int) ([]ExecEvent, int64, error) {
	return execEventsAfter(s, ctx, taskID, after, limit)
}

// execEventsAfter 的包级实现（转发壳见 ExecEventsAfter）。
func execEventsAfter(s *Store, ctx context.Context, taskID string, after int64, limit int) ([]ExecEvent, int64, error) {
	if limit <= 0 || limit > DefaultExecEventsRetention {
		limit = DefaultExecEventsRetention
	}
	var rows []ExecEvent
	if err := s.db.WithContext(ctx).
		Where("task_id = ? AND seq > ?", taskID, after).
		Order("seq ASC").Limit(limit).Find(&rows).Error; err != nil {
		return nil, 0, err
	}
	var minSeq int64
	if err := s.db.WithContext(ctx).Model(&ExecEvent{}).Where("task_id = ?", taskID).
		Select("COALESCE(MIN(seq), 0)").Scan(&minSeq).Error; err != nil {
		return nil, 0, err
	}
	var droppedBefore int64
	if minSeq > 1 {
		droppedBefore = minSeq - 1
	}
	return rows, droppedBefore, nil
}
