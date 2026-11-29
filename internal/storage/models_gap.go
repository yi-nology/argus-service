// models_gap.go —— 追平业界（报告 §3.3/§4）新增的表模型。
//
// 单独成文件而不是塞进 models.go：models.go 已贴行数阈值（架构门禁 400 行），
// 且这几张表属于「集成/调试面」新域，独立成文件更清楚。
//
// JSON tag 是 API 契约：键走 snake_case（与全站 `{code,data,message,trace_id}`
// 信封一致），Secret 一律 `json:"-"`——凭据只进不出。

package storage

import "time"

// WebhookSubscription 出站 webhook 订阅（G4）：外部系统订阅 Argus 事件。
// 与「入站 webhook」（平台→Argus）相反，这条是 Argus→外部。
//   - EventTypes 订阅的事件类型（逗号分隔）：task.done / task.failed /
//     finding.created / approval.pending / merge.done / push.done / '*'。
//   - Secret HMAC-SHA256 签名密钥（X-Argus-Signature: sha256=<hex>），
//     与入站 webhook 的平台签名同姿态——接收端必须验签后才可信。
//   - Status: active | disabled（禁用保留历史投递记录）。
type WebhookSubscription struct {
	ID       string `json:"id" gorm:"column:id;primaryKey;size:40"`
	TenantID string `json:"tenant_id,omitempty" gorm:"column:tenant_id;size:64;not null;default:default;index"`

	Name       string `json:"name,omitempty" gorm:"column:name;size:128"`
	URL        string `json:"url" gorm:"column:url;size:512;not null"`
	Secret     string `json:"-" gorm:"column:secret;size:128"`
	EventTypes string `json:"event_types" gorm:"column:event_types;size:255;not null;default:'*'"`

	Status    string    `json:"status" gorm:"column:status;size:16;not null;default:active"`
	CreatedBy string    `json:"created_by,omitempty" gorm:"column:created_by;size:64"`
	CreatedAt time.Time `json:"created_at" gorm:"column:created_at"`
	UpdatedAt time.Time `json:"updated_at" gorm:"column:updated_at"`
}

func (WebhookSubscription) TableName() string { return "webhook_subscriptions" }

// WebhookOutDelivery 出站投递账本（G4）：至少一次语义 + 指数退避 + 死信。
//   - Status: pending | delivered | failed（重试耗尽 → failed 即死信，人工可重放）
//   - Attempts/NextAt 驱动重试；LastError 留痕。
//   - EventKey 事件去重键（同一次业务事件对同一订阅只投一次）。
type WebhookOutDelivery struct {
	ID       string `json:"id" gorm:"column:id;primaryKey;size:40"`
	TenantID string `json:"tenant_id,omitempty" gorm:"column:tenant_id;size:64;not null;default:default;index"`

	SubscriptionID string `json:"subscription_id,omitempty" gorm:"column:subscription_id;size:40;index"`
	EventKey       string `json:"event_key" gorm:"column:event_key;size:128;uniqueIndex:idx_out_delivery,priority:1"`
	EventType      string `json:"event_type,omitempty" gorm:"column:event_type;size:48"`
	Payload        string `json:"payload,omitempty" gorm:"column:payload;type:text"`

	Status    string    `json:"status" gorm:"column:status;size:16;not null;default:pending"`
	Attempts  int       `json:"attempts" gorm:"column:attempts;not null;default:0"`
	NextAt    time.Time `json:"next_at" gorm:"column:next_at;index"`
	LastError string    `json:"last_error,omitempty" gorm:"column:last_error;size:512"`

	CreatedAt time.Time `json:"created_at" gorm:"column:created_at"`
	UpdatedAt time.Time `json:"updated_at" gorm:"column:updated_at"`
}

func (WebhookOutDelivery) TableName() string { return "webhook_out_deliveries" }

// WebhookInboundPayload 入站 webhook 载荷留痕（D4）：线上出问题时能重放，
// 不必等平台下一次自然触发。只存必要字段 + 载荷原文（限长），不存凭证。
//   - ReplayOf 非空 = 本条是某条历史载荷的重放（保留血缘）。
type WebhookInboundPayload struct {
	ID       string `json:"id" gorm:"column:id;primaryKey;size:40"`
	TenantID string `json:"tenant_id,omitempty" gorm:"column:tenant_id;size:64;not null;default:default;index"`

	Platform  string `json:"platform,omitempty" gorm:"column:platform;size:16;index"`
	EventID   string `json:"event_id,omitempty" gorm:"column:event_id;size:128;index"`
	EventType string `json:"event_type,omitempty" gorm:"column:event_type;size:48"`
	// Payload 载荷原文（截断到 ARGUS_WEBHOOK_PAYLOAD_CAP，缺省 256KB）。
	Payload string `json:"payload,omitempty" gorm:"column:payload;type:text"`
	// HeadersJSON 入站请求头（D4 完整重放的重建面）：JSON 编码的 header 名→值列表。
	// 存前剔除凭证类头（Authorization/Cookie 等）——留痕是排查/重放面，不是凭证库。
	HeadersJSON string `json:"headers_json,omitempty" gorm:"column:headers_json;type:text"`
	// SignatureOK 签名校验结果（false 也留痕——正是最需要排查的场景）。
	SignatureOK bool `json:"signature_ok" gorm:"column:signature_ok;not null;default:false"`
	// TaskID 该载荷派生出的任务（未派生为空）。
	TaskID   string `json:"task_id,omitempty" gorm:"column:task_id;size:40;index"`
	Outcome  string `json:"outcome,omitempty" gorm:"column:outcome;size:32"` // accepted | skipped | rejected | error
	Reason   string `json:"reason,omitempty" gorm:"column:reason;size:255"`
	ReplayOf string `json:"replay_of,omitempty" gorm:"column:replay_of;size:40"`

	ReceivedAt time.Time `json:"received_at" gorm:"column:received_at;index"`
}

func (WebhookInboundPayload) TableName() string { return "webhook_inbound_payloads" }
