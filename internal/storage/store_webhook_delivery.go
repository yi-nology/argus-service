// store_webhook_delivery.go —— G4 出站投递账本（webhook_out_deliveries）。
//
// 至少一次语义的机械面：到期认领（CAS 防多副本双发窗口）、成功/退避/死信三态
// 回写、死信人工重投。退避档位与尝试上限是发送侧策略（webhookout），这里不
// 知道也不该知道——存储只保「谁能拿这条去发、发完往哪落」。

package storage

import (
	"context"
	"time"

	"github.com/oekit/pkg/stringx"
	"gorm.io/gorm/clause"
)

// EnqueueWebhookDelivery 入账一条待投递（pending，next_at=now 即立即可发）。
// EventKey 唯一索引 = 同一次业务事件对同一订阅只入账一次（键在调用方拼好
// <事件键>|<订阅ID>）：重复入账静默吞（OnConflict DoNothing），发布侧可以
// 幂等重放同一事件而不产生双份投递。
func (s *Store) EnqueueWebhookDelivery(ctx context.Context, row *WebhookOutDelivery) error {
	return enqueueWebhookDelivery(s, ctx, row)
}

// ClaimDueWebhookDeliveries 认领到期投递（pending 且 next_at<=now，按 next_at
// 升序，最多 limit 条）。认领 = attempts+1 且 next_at 推到租约到期——认领与
// 发送之间的窗口内，别的副本看不到这条（CAS：UPDATE 带 attempts 旧值条件，
// RowsAffected=0 即已被别人拿走）。进程中途死掉：租约到期后行重新可见，
// 同一条可能被发两次——这是至少一次语义的接受面（接收端按 X-Argus-Delivery
// 幂等）。
func (s *Store) ClaimDueWebhookDeliveries(ctx context.Context, now time.Time, limit int, lease time.Duration) ([]WebhookOutDelivery, error) {
	return claimDueWebhookDeliveries(s, ctx, now, limit, lease)
}

// MarkWebhookDeliveryDelivered 终态：delivered（仅从 pending 迁移，防迟到回写
// 覆盖人工重投后的新一轮）。
func (s *Store) MarkWebhookDeliveryDelivered(ctx context.Context, id string) error {
	return markWebhookDeliveryDelivered(s, ctx, id)
}

// RescheduleWebhookDelivery 失败但未耗尽：保持 pending，写 next_at（退避到期点）
// 与 last_error 留痕。
func (s *Store) RescheduleWebhookDelivery(ctx context.Context, id string, nextAt time.Time, lastErr string) error {
	return rescheduleWebhookDelivery(s, ctx, id, nextAt, lastErr)
}

// FailWebhookDelivery 死信：status=failed（重试耗尽）。可经 RequeueWebhookDelivery
// 人工重投——死信不是垃圾桶，是待处置现场。
func (s *Store) FailWebhookDelivery(ctx context.Context, id, lastErr string) error {
	return failWebhookDelivery(s, ctx, id, lastErr)
}

// RequeueWebhookDelivery 死信人工重投：failed → pending、attempts 归零（重新给
// 一整轮尝试预算——人工重投是显式决策，不该只剩残余次数）。返回 requeued=false
// 表示行不存在或不在 failed 态（幂等/误操作双防）。
func (s *Store) RequeueWebhookDelivery(ctx context.Context, id string, now time.Time) (requeued bool, err error) {
	return requeueWebhookDelivery(s, ctx, id, now)
}

// ListWebhookDeliveries 投递账本查询（运维面）：status/subscriptionID 空 = 不过滤。
func (s *Store) ListWebhookDeliveries(ctx context.Context, status, subscriptionID string, limit int) ([]WebhookOutDelivery, error) {
	return listWebhookDeliveries(s, ctx, status, subscriptionID, limit)
}

// GetWebhookDelivery 按 ID 取单条投递账目；查无返回 (nil, nil)。
func (s *Store) GetWebhookDelivery(ctx context.Context, id string) (*WebhookOutDelivery, error) {
	return getWebhookDelivery(s, ctx, id)
}

func getWebhookDelivery(s *Store, ctx context.Context, id string) (*WebhookOutDelivery, error) {
	var out WebhookOutDelivery
	err := s.db.WithContext(ctx).Where("id = ?", id).First(&out).Error
	if err != nil {
		if errorsIsNotFound(err) {
			return nil, nil
		}
		return nil, err
	}
	return &out, nil
}

func enqueueWebhookDelivery(s *Store, ctx context.Context, row *WebhookOutDelivery) error {
	now := time.Now()
	if row.ID == "" {
		row.ID = NewWebhookDeliveryID()
	}
	if row.Status == "" {
		row.Status = StatusPending
	}
	row.Attempts = 0
	if row.NextAt.IsZero() {
		row.NextAt = now
	}
	row.CreatedAt, row.UpdatedAt = now, now
	return s.db.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(row).Error
}

func claimDueWebhookDeliveries(s *Store, ctx context.Context, now time.Time, limit int, lease time.Duration) ([]WebhookOutDelivery, error) {
	var due []WebhookOutDelivery
	if err := s.db.WithContext(ctx).
		Where("status = ? AND next_at <= ?", StatusPending, now).
		Order("next_at ASC").Limit(limit).Find(&due).Error; err != nil {
		return nil, err
	}
	out := make([]WebhookOutDelivery, 0, len(due))
	for _, row := range due {
		// CAS 认领：attempts 旧值进 WHERE，改了就说明别人已先手。
		res := s.db.WithContext(ctx).Model(&WebhookOutDelivery{}).
			Where("id = ? AND status = ? AND attempts = ?", row.ID, StatusPending, row.Attempts).
			Updates(map[string]any{
				"attempts":   row.Attempts + 1,
				"next_at":    now.Add(lease),
				"updated_at": now,
			})
		if res.Error != nil {
			return out, res.Error
		}
		if res.RowsAffected == 0 {
			continue // 已被别的副本认领/状态已变
		}
		row.Attempts++
		row.NextAt = now.Add(lease)
		out = append(out, row)
	}
	return out, nil
}

func markWebhookDeliveryDelivered(s *Store, ctx context.Context, id string) error {
	return s.db.WithContext(ctx).Model(&WebhookOutDelivery{}).
		Where("id = ? AND status = ?", id, StatusPending).
		Updates(map[string]any{"status": WebhookDelivDelivered, "updated_at": time.Now()}).Error
}

func rescheduleWebhookDelivery(s *Store, ctx context.Context, id string, nextAt time.Time, lastErr string) error {
	return s.db.WithContext(ctx).Model(&WebhookOutDelivery{}).
		Where("id = ? AND status = ?", id, StatusPending).
		Updates(map[string]any{"next_at": nextAt, "last_error": truncateErr(lastErr), "updated_at": time.Now()}).Error
}

func failWebhookDelivery(s *Store, ctx context.Context, id, lastErr string) error {
	return s.db.WithContext(ctx).Model(&WebhookOutDelivery{}).
		Where("id = ?", id).
		Updates(map[string]any{"status": StatusFailed, "last_error": truncateErr(lastErr), "updated_at": time.Now()}).Error
}

func requeueWebhookDelivery(s *Store, ctx context.Context, id string, now time.Time) (bool, error) {
	res := s.db.WithContext(ctx).Model(&WebhookOutDelivery{}).
		Where("id = ? AND status = ?", id, StatusFailed).
		Updates(map[string]any{"status": StatusPending, "attempts": 0, "next_at": now, "updated_at": now})
	return res.RowsAffected > 0, res.Error
}

func listWebhookDeliveries(s *Store, ctx context.Context, status, subscriptionID string, limit int) ([]WebhookOutDelivery, error) {
	limit = listPage50Max200Fallback.NormalizeLimit(limit)
	q := s.db.WithContext(ctx).Order("created_at DESC").Limit(limit)
	if status != "" {
		q = q.Where("status = ?", status)
	}
	if subscriptionID != "" {
		q = q.Where("subscription_id = ?", subscriptionID)
	}
	var out []WebhookOutDelivery
	return out, q.Find(&out).Error
}

// truncateErr last_error 列（size:512）的落库截断：错误串可任意长（响应体
// 片段/URL），不截会撑爆行或被方言截断成半个 UTF-8。stringx.TruncBytes
// 保证切点落在 rune 边界（原手写 msg[:max] 会腰斩多字节）。
func truncateErr(msg string) string {
	const max = 500
	out, _ := stringx.TruncBytes(msg, max)
	return out
}
