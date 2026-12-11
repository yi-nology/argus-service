// rpolicy.go —— ReviewPolicy 持久化模型（#16 后半批次 1b / V13.4）：策略
// 工作副本 + 不可变版本快照 + 仓库绑定。配置语义校验在 internal/rpolicy；
// 信任锚点与发布编排、审计在 service 层。租户列第一列进唯一索引首列。

package storage

import (
	"time"
)

// ReviewPolicy 策略工作副本（可编辑；发布时快照到 review_policy_versions）。
type ReviewPolicy struct {
	TenantID       string     `gorm:"column:tenant_id;size:64;not null;default:default;uniqueIndex:idx_rpolicy_slug,priority:1;index:idx_rpolicy_status,priority:1"`
	ID             string     `gorm:"column:id;primaryKey;size:40"`
	Slug           string     `gorm:"column:slug;size:64;not null;uniqueIndex:idx_rpolicy_slug,priority:2"`
	Name           string     `gorm:"column:name;size:128;not null"`
	Description    string     `gorm:"column:description;size:200"`
	Status         string     `gorm:"column:status;size:16;not null;default:draft;index:idx_rpolicy_status,priority:2"`
	SchemaVersion  string     `gorm:"column:schema_version;size:32;not null"`
	ConfigJSON     string     `gorm:"column:config_json;type:text"`
	CurrentVersion int        `gorm:"column:current_version;not null;default:0"`
	Dirty          bool       `gorm:"column:dirty;not null;default:false"`
	CreatedBy      string     `gorm:"column:created_by;size:128"`
	UpdatedBy      string     `gorm:"column:updated_by;size:128"`
	CreatedAt      time.Time  `gorm:"column:created_at"`
	UpdatedAt      time.Time  `gorm:"column:updated_at"`
	DeletedAt      *time.Time `gorm:"column:deleted_at;index"`
}

// TableName 表名。
func (ReviewPolicy) TableName() string { return "review_policies" }

// ReviewPolicyVersion 不可变发布快照（version 从 1 递增；同 policy 唯一）。
type ReviewPolicyVersion struct {
	TenantID   string    `gorm:"column:tenant_id;size:64;not null;default:default;index"`
	ID         string    `gorm:"column:id;primaryKey;size:40"`
	PolicyID   string    `gorm:"column:policy_id;size:40;not null;uniqueIndex:idx_rpolicy_version,priority:1"`
	Version    int       `gorm:"column:version;not null;uniqueIndex:idx_rpolicy_version,priority:2"`
	ConfigJSON string    `gorm:"column:config_json;type:text;not null"`
	Note       string    `gorm:"column:note;size:255"`
	CreatedBy  string    `gorm:"column:created_by;size:128"`
	CreatedAt  time.Time `gorm:"column:created_at"`
}

// TableName 表名。
func (ReviewPolicyVersion) TableName() string { return "review_policy_versions" }

// ReviewPolicyBinding 仓库坐标绑定（坐标同租户唯一；解绑=删行）。
type ReviewPolicyBinding struct {
	TenantID  string    `gorm:"column:tenant_id;size:64;not null;default:default;uniqueIndex:idx_rpolicy_binding_coord,priority:1"`
	ID        string    `gorm:"column:id;primaryKey;size:40"`
	PolicyID  string    `gorm:"column:policy_id;size:40;not null;index:idx_rpolicy_binding_policy"`
	Platform  string    `gorm:"column:platform;size:32;not null;uniqueIndex:idx_rpolicy_binding_coord,priority:2"`
	Owner     string    `gorm:"column:owner;size:128;not null;uniqueIndex:idx_rpolicy_binding_coord,priority:3"`
	Repo      string    `gorm:"column:repo;size:128;not null;uniqueIndex:idx_rpolicy_binding_coord,priority:4"`
	CreatedBy string    `gorm:"column:created_by;size:128"`
	CreatedAt time.Time `gorm:"column:created_at"`
}

// TableName 表名。
func (ReviewPolicyBinding) TableName() string { return "review_policy_bindings" }

// NewReviewPolicyID 生成 policy ID。
func NewReviewPolicyID() string { return newReviewBotID("rp-") }

// NewReviewPolicyVersionID 生成版本快照 ID。
func NewReviewPolicyVersionID() string { return newReviewBotID("rpv-") }

// NewReviewPolicyBindingID 生成绑定 ID。
func NewReviewPolicyBindingID() string { return newReviewBotID("rpb-") }
