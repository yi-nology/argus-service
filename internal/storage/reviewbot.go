// reviewbot.go —— ReviewBot 持久化模型（V12-a）：bot 工作副本、不可变版本
// 快照、仓库绑定。
//
// 分层：本文件只定 GORM 形状/表名/ID；配置语义校验在 internal/bot，信任锚点
// 与版本编排在 service。租户列是第一列并进唯一索引首列（#87 纪律），查询谓词
// 由 tenant callback 自动注入。

package storage

import (
	"strings"
	"time"

	"github.com/oekit/pkg/stringx"

	"github.com/yi-nology/argus/internal/bot"
)

// ReviewBot Bot 工作副本（可编辑；发布时快照到 review_bot_versions）。
type ReviewBot struct {
	TenantID       string     `gorm:"column:tenant_id;size:64;not null;default:default;uniqueIndex:idx_reviewbot_slug,priority:1;index:idx_reviewbot_status,priority:1"`
	ID             string     `gorm:"column:id;primaryKey;size:40"`
	Slug           string     `gorm:"column:slug;size:64;not null;uniqueIndex:idx_reviewbot_slug,priority:2"`
	Name           string     `gorm:"column:name;size:128;not null"`
	Description    string     `gorm:"column:description;size:512"`
	Status         string     `gorm:"column:status;size:16;not null;default:draft;index:idx_reviewbot_status,priority:2"`
	Role           string     `gorm:"column:role;size:32;not null"`
	Harness        string     `gorm:"column:harness;size:128;not null"`
	ExecutionMode  string     `gorm:"column:execution_mode;size:16;not null;default:native"`
	GateMode       string     `gorm:"column:gate_mode;size:16;not null;default:advisory"`
	Instructions   string     `gorm:"column:instructions;type:text"`
	SkillRefsJSON  string     `gorm:"column:skill_refs_json;type:text"`
	TriggersJSON   string     `gorm:"column:triggers_json;type:text"`
	ExecutionJSON  string     `gorm:"column:execution_json;type:text"`
	Model          string     `gorm:"column:model;size:128"`
	SchemaVersion  string     `gorm:"column:schema_version;size:32;not null"`
	CurrentVersion int        `gorm:"column:current_version;not null;default:0"`
	Dirty          bool       `gorm:"column:dirty;not null;default:false"`
	CreatedBy      string     `gorm:"column:created_by;size:128"`
	UpdatedBy      string     `gorm:"column:updated_by;size:128"`
	CreatedAt      time.Time  `gorm:"column:created_at"`
	UpdatedAt      time.Time  `gorm:"column:updated_at"`
	DeletedAt      *time.Time `gorm:"column:deleted_at;index"`
}

// TableName 表名。
func (ReviewBot) TableName() string { return "review_bots" }

// ReviewBotVersion 不可变发布快照（version 从 1 递增；同 bot 唯一）。
type ReviewBotVersion struct {
	TenantID   string    `gorm:"column:tenant_id;size:64;not null;default:default;index"`
	ID         string    `gorm:"column:id;primaryKey;size:40"`
	BotID      string    `gorm:"column:bot_id;size:40;not null;uniqueIndex:idx_reviewbot_version,priority:1"`
	Version    int       `gorm:"column:version;not null;uniqueIndex:idx_reviewbot_version,priority:2"`
	ConfigJSON string    `gorm:"column:config_json;type:longtext;not null"`
	Note       string    `gorm:"column:note;size:255"`
	CreatedBy  string    `gorm:"column:created_by;size:128"`
	CreatedAt  time.Time `gorm:"column:created_at"`
}

// TableName 表名。
func (ReviewBotVersion) TableName() string { return "review_bot_versions" }

// ReviewBotBinding Bot 与仓库的绑定（V12-b 消费；V12-a 建表）。
type ReviewBotBinding struct {
	TenantID  string    `gorm:"column:tenant_id;size:64;not null;default:default;uniqueIndex:idx_reviewbot_binding,priority:1"`
	ID        string    `gorm:"column:id;primaryKey;size:40"`
	BotID     string    `gorm:"column:bot_id;size:40;not null;uniqueIndex:idx_reviewbot_binding,priority:2;index:idx_reviewbot_binding_bot,priority:1"`
	Platform  string    `gorm:"column:platform;size:16;not null;uniqueIndex:idx_reviewbot_binding,priority:3"`
	Owner     string    `gorm:"column:owner;size:128;not null;uniqueIndex:idx_reviewbot_binding,priority:4"`
	Repo      string    `gorm:"column:repo;size:128;not null;uniqueIndex:idx_reviewbot_binding,priority:5"`
	Enabled   bool      `gorm:"column:enabled;not null;default:true"`
	Priority  int       `gorm:"column:priority;not null;default:0"`
	CreatedBy string    `gorm:"column:created_by;size:128"`
	CreatedAt time.Time `gorm:"column:created_at"`
}

// TableName 表名。
func (ReviewBotBinding) TableName() string { return "review_bot_bindings" }

// NewReviewBotID 生成 Bot ID（rb- 前缀，与 NewTaskID 同构）。
func NewReviewBotID() string { return newReviewBotID("rb-") }

// NewReviewBotVersionID 生成版本快照 ID。
func NewReviewBotVersionID() string { return newReviewBotID("rbv-") }

// NewReviewBotBindingID 生成绑定 ID。
func NewReviewBotBindingID() string { return newReviewBotID("rbb-") }

func newReviewBotID(prefix string) string {
	return prefix + strings.ToLower(strings.ReplaceAll(stringx.UUIDv4(), "-", ""))[:16] +
		time.Now().Format("01021504")
}

// NewReviewBot 构造默认草稿（状态 draft、当前版本 0）。
func NewReviewBot(createdBy string) *ReviewBot {
	now := time.Now()
	return &ReviewBot{
		ID:            NewReviewBotID(),
		Status:        bot.StatusDraft,
		SchemaVersion: bot.SchemaV1,
		CreatedBy:     createdBy,
		UpdatedBy:     createdBy,
		CreatedAt:     now,
		UpdatedAt:     now,
	}
}
