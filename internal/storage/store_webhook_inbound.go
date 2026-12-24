// store_webhook_inbound.go —— D4 入站 webhook 载荷留痕（webhook_inbound_payloads）。
//
// 为什么留痕：线上 webhook 出问题（解析错、过滤误杀、幂等误吞）只能等下一次
// 自然触发才能复现；留下载荷原文 + 当时的判定结果，就能在修好解析后立刻重放
// 验证，不必等平台再发一次。只存必要字段，不存签名头/凭证——留痕是排查面，
// 不是凭据仓库。

package storage

import (
	"context"
	"fmt"
	"time"
)

// InsertWebhookInboundPayload 落一条入站留痕（含重放行：ReplayOf 非空即血缘）。
// 一条入站请求一条记录，重放再产一条——原始与重放各自独立留痕，排查时能对照
// 「当时判了什么、这次判了什么」。
func (s *Store) InsertWebhookInboundPayload(ctx context.Context, row *WebhookInboundPayload) error {
	return insertWebhookInboundPayload(s, ctx, row)
}

// GetWebhookInboundPayload 按 ID 取单条（含重放行）；查无返回 (nil, nil)。
func (s *Store) GetWebhookInboundPayload(ctx context.Context, id string) (*WebhookInboundPayload, error) {
	return getWebhookInboundPayload(s, ctx, id)
}

// ListWebhookInboundPayloads 留痕查询（运维面）：platform 空 = 全平台；
// since 非零 = 只看该时刻之后（received_at >= since）。
func (s *Store) ListWebhookInboundPayloads(ctx context.Context, platform string, since time.Time, limit int) ([]WebhookInboundPayload, error) {
	return listWebhookInboundPayloads(s, ctx, platform, since, limit)
}

func insertWebhookInboundPayload(s *Store, ctx context.Context, row *WebhookInboundPayload) error {
	if row.ID == "" {
		row.ID = NewWebhookInboundID()
	}
	if row.ReceivedAt.IsZero() {
		row.ReceivedAt = time.Now()
	}
	return s.db.WithContext(ctx).Create(row).Error
}

func getWebhookInboundPayload(s *Store, ctx context.Context, id string) (*WebhookInboundPayload, error) {
	var out WebhookInboundPayload
	err := s.db.WithContext(ctx).Where("id = ?", id).First(&out).Error
	if err != nil {
		if errorsIsNotFound(err) {
			return nil, nil
		}
		return nil, err
	}
	return &out, nil
}

// UpdateWebhookInboundPayloadOutcome 回填入站载荷行的派生任务 ID 与最终处置结果
// （live webhook 在 admission 阶段先落库，建任务/去重后补写 task_id 供重放短路与审计关联）。
func (s *Store) UpdateWebhookInboundPayloadOutcome(ctx context.Context, id, taskID, outcome string) error {
	return updateWebhookInboundPayloadOutcome(s, ctx, id, taskID, outcome)
}

func updateWebhookInboundPayloadOutcome(s *Store, ctx context.Context, id, taskID, outcome string) error {
	if id == "" {
		return nil
	}
	updates := map[string]any{}
	if taskID != "" {
		updates["task_id"] = taskID
	}
	if outcome != "" {
		updates["outcome"] = outcome
	}
	if len(updates) == 0 {
		return nil
	}
	return s.withWrite(func() error {
		res := s.db.WithContext(ctx).Model(&WebhookInboundPayload{}).
			Where("id = ?", id).Updates(updates)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return fmt.Errorf("storage: webhook inbound payload %q 不存在或不属于当前租户", id)
		}
		return nil
	})
}

func listWebhookInboundPayloads(s *Store, ctx context.Context, platform string, since time.Time, limit int) ([]WebhookInboundPayload, error) {
	limit = listPage50Max200Fallback.NormalizeLimit(limit)
	q := s.db.WithContext(ctx).Order("received_at DESC").Limit(limit)
	if platform != "" {
		q = q.Where("platform = ?", platform)
	}
	if !since.IsZero() {
		q = q.Where("received_at >= ?", since)
	}
	var out []WebhookInboundPayload
	return out, q.Find(&out).Error
}
