// reviewflow.go —— V13 Review Workflow 持久化模型：工作副本、不可变版本快照、
// 仓库绑定。
//
// 分层：本文件只定 GORM 形状/表名/ID；DSL 语义在 internal/reviewflow，Bot 信任锚
// 与编排校验在 service/runner。租户列第一列并进唯一索引首列（#87 纪律）。
package storage

import (
	"strings"
	"time"

	"github.com/oekit/pkg/stringx"

	"github.com/yi-nology/argus/internal/bot"
	"github.com/yi-nology/argus/internal/reviewflow"
)

// ReviewWorkflow 工作流工作副本（可编辑；发布时快照到版本表）。
type ReviewWorkflow struct {
	TenantID       string     `gorm:"column:tenant_id;size:64;not null;default:default;uniqueIndex:idx_reviewflow_slug,priority:1;index:idx_reviewflow_status,priority:1"`
	ID             string     `gorm:"column:id;primaryKey;size:40"`
	Slug           string     `gorm:"column:slug;size:64;not null;uniqueIndex:idx_reviewflow_slug,priority:2"`
	Name           string     `gorm:"column:name;size:128;not null"`
	Description    string     `gorm:"column:description;size:512"`
	Status         string     `gorm:"column:status;size:16;not null;default:draft;index:idx_reviewflow_status,priority:2"`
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
func (ReviewWorkflow) TableName() string { return "review_workflows" }

// ReviewWorkflowVersion 不可变发布快照（version 从 1 递增）。
type ReviewWorkflowVersion struct {
	TenantID   string    `gorm:"column:tenant_id;size:64;not null;default:default;index"`
	ID         string    `gorm:"column:id;primaryKey;size:40"`
	WorkflowID string    `gorm:"column:workflow_id;size:40;not null;uniqueIndex:idx_reviewflow_version,priority:1"`
	Version    int       `gorm:"column:version;not null;uniqueIndex:idx_reviewflow_version,priority:2"`
	ConfigJSON string    `gorm:"column:config_json;type:text;not null"`
	Note       string    `gorm:"column:note;size:255"`
	CreatedBy  string    `gorm:"column:created_by;size:128"`
	CreatedAt  time.Time `gorm:"column:created_at"`
}

// TableName 表名。
func (ReviewWorkflowVersion) TableName() string { return "review_workflow_versions" }

// ReviewWorkflowBinding 工作流与仓库的绑定（与 Bot 绑定互斥，service 校验）。
type ReviewWorkflowBinding struct {
	TenantID   string    `gorm:"column:tenant_id;size:64;not null;default:default;uniqueIndex:idx_reviewflow_binding,priority:1"`
	ID         string    `gorm:"column:id;primaryKey;size:40"`
	WorkflowID string    `gorm:"column:workflow_id;size:40;not null;uniqueIndex:idx_reviewflow_binding,priority:2;index:idx_reviewflow_binding_wf,priority:1"`
	Platform   string    `gorm:"column:platform;size:16;not null;uniqueIndex:idx_reviewflow_binding,priority:3"`
	Owner      string    `gorm:"column:owner;size:128;not null;uniqueIndex:idx_reviewflow_binding,priority:4"`
	Repo       string    `gorm:"column:repo;size:128;not null;uniqueIndex:idx_reviewflow_binding,priority:5"`
	Enabled    bool      `gorm:"column:enabled;not null;default:true"`
	Priority   int       `gorm:"column:priority;not null;default:0"`
	CreatedBy  string    `gorm:"column:created_by;size:128"`
	CreatedAt  time.Time `gorm:"column:created_at"`
}

// TableName 表名。
func (ReviewWorkflowBinding) TableName() string { return "review_workflow_bindings" }

// NewReviewWorkflowID 生成工作流 ID。
func NewReviewWorkflowID() string { return newReviewFlowID("rw-") }

// NewReviewWorkflowVersionID 生成版本快照 ID。
func NewReviewWorkflowVersionID() string { return newReviewFlowID("rwv-") }

// NewReviewWorkflowBindingID 生成绑定 ID。
func NewReviewWorkflowBindingID() string { return newReviewFlowID("rwb-") }

func newReviewFlowID(prefix string) string {
	return prefix + strings.ToLower(strings.ReplaceAll(stringx.UUIDv4(), "-", ""))[:16] +
		time.Now().Format("01021504")
}

// NewReviewWorkflow 新建草稿行。
func NewReviewWorkflow(createdBy string) *ReviewWorkflow {
	now := time.Now()
	return &ReviewWorkflow{
		ID:            NewReviewWorkflowID(),
		Status:        bot.StatusDraft,
		SchemaVersion: reviewflow.SchemaV1,
		CreatedBy:     createdBy,
		CreatedAt:     now,
		UpdatedAt:     now,
	}
}
