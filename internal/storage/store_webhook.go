// store_webhook.go —— G4 出站 webhook 订阅面（webhook_subscriptions）。
//
// 存储只做机械（行 CRUD）；订阅匹配、签名、退避等策略在 webhookout——
// 状态机策略留在发送侧，存储侧只保词表与行语义，换策略不动表。

package storage

import (
	"context"
	"strings"
	"time"

	"github.com/oekit/pkg/stringx"
	"gorm.io/gorm"
)

// 出站 webhook 词表（常量单源：跨包一律引用 storage.Xxx，不手抄字面量）。
// pending/failed 与任务状态同词形，直接复用 StatusPending/StatusFailed，
// 不再起同值副本——第二份常量就是第二份会漂移的真相。
const (
	// WebhookSubStatusActive 订阅生效中（参与事件匹配与投递）。
	WebhookSubStatusActive = "active"
	// WebhookSubStatusDisabled 人工停用：保留历史投递记录，不再匹配新事件。
	WebhookSubStatusDisabled = "disabled"

	// WebhookDelivDelivered 投递终态：目标已回 2xx（至少一次语义下的成功侧）。
	// pending → delivered | failed(StatusFailed)。
	WebhookDelivDelivered = "delivered"

	// 入站载荷处理结果词表（D4）：accepted 建了任务 / skipped 被过滤或幂等命中 /
	// rejected 被准入拒绝（签名、限速、白名单）/ error 处理内部错误。
	WebhookOutcomeAccepted = "accepted"
	WebhookOutcomeSkipped  = "skipped"
	WebhookOutcomeRejected = "rejected"
	WebhookOutcomeError    = "error"
)

// NewWebhookSubscriptionID / NewWebhookDeliveryID / NewWebhookInboundID 行 ID
// （带域前缀，运维排查一眼可辨来源表；uuid16 + 月日时分，与 NewTaskID 同姿态）。
func NewWebhookSubscriptionID() string { return newWebhookRowID("ws-") }
func NewWebhookDeliveryID() string     { return newWebhookRowID("wd-") }
func NewWebhookInboundID() string      { return newWebhookRowID("wi-") }

func newWebhookRowID(prefix string) string {
	return prefix + strings.ToLower(strings.ReplaceAll(stringx.UUIDv4(), "-", ""))[:16] +
		time.Now().Format("01021504")
}

// ---------- 订阅 CRUD（webhook_subscriptions） ----------

// CreateWebhookSubscription 落一条订阅。ID/时间戳由本入口写定（调用方只给业务字段），
// Secret 为空合法（接收端不验签——出站侧仍照签，密钥可后补）。
func (s *Store) CreateWebhookSubscription(ctx context.Context, sub *WebhookSubscription) error {
	return createWebhookSubscription(s, ctx, sub)
}

// ListWebhookSubscriptions 列订阅（含 disabled：运维要能看见并启停，不是删）。
func (s *Store) ListWebhookSubscriptions(ctx context.Context) ([]WebhookSubscription, error) {
	return listWebhookSubscriptions(s, ctx)
}

// GetWebhookSubscription 按 ID 取单条；查无返回 (nil, nil)（调用方映射 404）。
func (s *Store) GetWebhookSubscription(ctx context.Context, id string) (*WebhookSubscription, error) {
	return getWebhookSubscription(s, ctx, id)
}

// DeleteWebhookSubscription 删订阅。投递账本刻意不级联删——历史投递是审计事实，
// 删订阅后仍可查（subscription_id 指向已删行，属预期悬垂）。
func (s *Store) DeleteWebhookSubscription(ctx context.Context, id string) error {
	return deleteWebhookSubscription(s, ctx, id)
}

// SetWebhookSubscriptionStatus 启停（active/disabled 词表见本文件常量）。
// 返回 changed=false 表示行不存在（调用方映射 404）。
func (s *Store) SetWebhookSubscriptionStatus(ctx context.Context, id, status string) (changed bool, err error) {
	return setWebhookSubscriptionStatus(s, ctx, id, status)
}

func createWebhookSubscription(s *Store, ctx context.Context, sub *WebhookSubscription) error {
	now := time.Now()
	if sub.ID == "" {
		sub.ID = NewWebhookSubscriptionID()
	}
	if sub.Status == "" {
		sub.Status = WebhookSubStatusActive
	}
	if sub.EventTypes == "" {
		sub.EventTypes = "*" // 缺省全订：显式收窄由调用方给清单
	}
	sub.CreatedAt, sub.UpdatedAt = now, now
	return s.db.WithContext(ctx).Create(sub).Error
}

func listWebhookSubscriptions(s *Store, ctx context.Context) ([]WebhookSubscription, error) {
	var out []WebhookSubscription
	err := s.db.WithContext(ctx).Order("created_at DESC").Find(&out).Error
	return out, err
}

func getWebhookSubscription(s *Store, ctx context.Context, id string) (*WebhookSubscription, error) {
	var out WebhookSubscription
	err := s.db.WithContext(ctx).Where("id = ?", id).First(&out).Error
	if err != nil {
		if errorsIsNotFound(err) {
			return nil, nil
		}
		return nil, err
	}
	return &out, nil
}

func deleteWebhookSubscription(s *Store, ctx context.Context, id string) error {
	return s.db.WithContext(ctx).Where("id = ?", id).Delete(&WebhookSubscription{}).Error
}

func setWebhookSubscriptionStatus(s *Store, ctx context.Context, id, status string) (bool, error) {
	res := s.db.WithContext(ctx).Model(&WebhookSubscription{}).
		Where("id = ?", id).
		Updates(map[string]any{"status": status, "updated_at": time.Now()})
	return res.RowsAffected > 0, res.Error
}

// errorsIsNotFound 查无记录判定（quiet 路径共用；gorm.ErrRecordNotFound 语义稳定）。
func errorsIsNotFound(err error) bool { return err == gorm.ErrRecordNotFound }
