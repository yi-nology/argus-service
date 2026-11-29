// Package webhookout —— G4 出站 webhook：Argus 业务事件 → 外部订阅方。
//
// 语义边界（先读这个再改代码）：
//   - 至少一次：投递可能重复（认领与发送之间进程死掉、租约到期后重见），
//     接收端按 X-Argus-Delivery 幂等；不承诺恰好一次。
//   - 发布是事务外 best-effort 小写：业务终态不因订阅面故障而失败（发布失败
//     只告警）；投递靠账本 + 重试环收敛，不靠发布点同步完成。
//   - 签名是对**原始 body 字节**的 HMAC-SHA256（X-Argus-Signature: sha256=<hex>），
//     接收端必须验签后才可信；密钥按订阅独立。
//   - SSRF：订阅目标走 internal/outbound 半可信档（warn 记录/enforce 拒绝），
//     发送侧复用 SemiTrustedClient（拨号守卫 + 逐跳重定向复验）双层收口。
package webhookout

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/oekit/logx"

	"github.com/yi-nology/argus/internal/storage"
)

// 出站事件类型词表（订阅匹配的 wire 契约；新增事件先加这里再发——
// 订阅方按这些词订阅，字面量散写必漂移）。
const (
	EventTaskDone        = "task.done"
	EventTaskFailed      = "task.failed"
	EventFindingCreated  = "finding.created"
	EventApprovalPending = "approval.pending"
	EventMergeDone       = "merge.done"
	EventPushDone        = "push.done"
	// EventAny 订阅侧通配：EventTypes 里含本词 = 订阅全部事件。
	EventAny = "*"
)

// Publisher 事件发布口（G4）：业务事件发生处调用；实现负责订阅匹配与投递
// 账本落库。payload 会被 JSON 序列化为投递 body（经 PublishEvent 时可带
// 业务去重键，见 Bus）。
type Publisher interface {
	Publish(ctx context.Context, eventType string, payload any) error
}

// Bus 基于 Store 的默认发布实现：匹配生效订阅 → 每订阅入账一条
// WebhookOutDelivery（pending）→ StartRetryLoop 的重试环异步投递。
type Bus struct {
	store *storage.Store
	log   logx.Logger
}

// NewBus 装配发布口。log 允许 nil（记 Nop）。
func NewBus(store *storage.Store, log logx.Logger) *Bus {
	if log == nil {
		log = logx.Nop()
	}
	return &Bus{store: store, log: log}
}

var _ Publisher = (*Bus)(nil)

// Publish Publisher 契约：每次调用视为一个**新**业务事件（去重键自生成，
// 不做跨调用幂等）。需要业务级幂等（同一任务重复发布只投一次）走 PublishEvent
// 传确定性键（Notify 帮助函数即是）。
func (b *Bus) Publish(ctx context.Context, eventType string, payload any) error {
	return b.PublishEvent(ctx, eventType, newEventKey(eventType), payload)
}

// PublishEvent 带业务去重键的发布：eventKey 是业务事件身份（如 task.done:t-1），
// 同键重复发布幂等（每订阅一行账目，唯一索引兜底）。payload 出错即整体拒绝
// （半序列化的载荷发出去就是事故）。
func (b *Bus) PublishEvent(ctx context.Context, eventType, eventKey string, payload any) error {
	if eventType == "" {
		return fmt.Errorf("webhookout: 事件类型为空")
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("webhookout: 载荷序列化失败: %w", err)
	}
	subs, err := b.store.ListWebhookSubscriptions(ctx)
	if err != nil {
		return fmt.Errorf("webhookout: 列订阅失败: %w", err)
	}
	now := time.Now()
	for i := range subs {
		sub := &subs[i]
		if sub.Status != storage.WebhookSubStatusActive {
			continue // 停用 = 不匹配新事件；已入账的投递照常收敛（至少一次不打折）
		}
		if !matchEventTypes(sub.EventTypes, eventType) {
			continue
		}
		row := &storage.WebhookOutDelivery{
			TenantID:       sub.TenantID,
			SubscriptionID: sub.ID,
			// EventKey 拼订阅 ID：唯一索引的语义是「同一次业务事件对同一订阅
			// 只投一次」，列上单列唯一 ⇒ 键必须自带订阅维度。
			EventKey:  eventKey + "|" + sub.ID,
			EventType: eventType,
			Payload:   string(body),
			NextAt:    now,
		}
		if err := b.store.EnqueueWebhookDelivery(ctx, row); err != nil {
			b.log.Warn("argus.webhookout.enqueue_failed", "event", eventType,
				"subscription", sub.ID, "error", err.Error())
			continue // 单订阅入账失败不拖累兄弟订阅（best-effort 逐条）
		}
	}
	return nil
}

// matchEventTypes 订阅清单匹配：'*' 通配；其余按逗号清单精确匹配（去空白）。
func matchEventTypes(list, eventType string) bool {
	for _, t := range strings.Split(list, ",") {
		t = strings.TrimSpace(t)
		if t == EventAny || t == eventType {
			return true
		}
	}
	return false
}

// newEventKey 生成事件键（Publish 无键形态用）：类型前缀 + 随机 8 字节——
// 不带时间戳（重复投递的时间戳会变，反而破坏不了重复）。
func newEventKey(eventType string) string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return eventType + ":" + hex.EncodeToString(b[:])
}
