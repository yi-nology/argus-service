// hprofile.go —— HarnessProfile 持久化模型（V13.3）：profile 工作副本 +
// 不可变版本快照。配置语义校验在 internal/hprofile；信任锚点（harness 已
// 装配/启用）与发布编排在 service。租户列第一列进唯一索引首列（#87 纪律）。

package storage

import (
	"context"
	"time"

	"github.com/yi-nology/argus/internal/hprofile"
)

// HarnessProfile profile 工作副本（可编辑；发布时快照到 harness_profile_versions）。
type HarnessProfile struct {
	TenantID       string     `gorm:"column:tenant_id;size:64;not null;default:default;uniqueIndex:idx_hprofile_slug,priority:1;index:idx_hprofile_status,priority:1"`
	ID             string     `gorm:"column:id;primaryKey;size:40"`
	Slug           string     `gorm:"column:slug;size:64;not null;uniqueIndex:idx_hprofile_slug,priority:2"`
	Name           string     `gorm:"column:name;size:128;not null"`
	Description    string     `gorm:"column:description;size:512"`
	Status         string     `gorm:"column:status;size:16;not null;default:draft;index:idx_hprofile_status,priority:2"`
	Harness        string     `gorm:"column:harness;size:128;not null;index:idx_hprofile_harness"`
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
func (HarnessProfile) TableName() string { return "harness_profiles" }

// HarnessProfileVersion 不可变发布快照（version 从 1 递增；同 profile 唯一）。
type HarnessProfileVersion struct {
	TenantID   string    `gorm:"column:tenant_id;size:64;not null;default:default;index"`
	ID         string    `gorm:"column:id;primaryKey;size:40"`
	ProfileID  string    `gorm:"column:profile_id;size:40;not null;uniqueIndex:idx_hprofile_version,priority:1"`
	Version    int       `gorm:"column:version;not null;uniqueIndex:idx_hprofile_version,priority:2"`
	ConfigJSON string    `gorm:"column:config_json;type:text;not null"`
	Note       string    `gorm:"column:note;size:255"`
	CreatedBy  string    `gorm:"column:created_by;size:128"`
	CreatedAt  time.Time `gorm:"column:created_at"`
}

// TableName 表名。
func (HarnessProfileVersion) TableName() string { return "harness_profile_versions" }

// NewHarnessProfileID 生成 profile ID。
func NewHarnessProfileID() string { return newReviewBotID("hp-") }

// NewHarnessProfileVersionID 生成版本快照 ID。
func NewHarnessProfileVersionID() string { return newReviewBotID("hpv-") }

// NewHarnessProfile 构造默认草稿（状态 draft、当前版本 0）。
func NewHarnessProfile(createdBy string) *HarnessProfile {
	now := time.Now()
	return &HarnessProfile{
		ID:            NewHarnessProfileID(),
		Status:        hprofile.StatusDraft,
		SchemaVersion: hprofile.SchemaV1,
		CreatedBy:     createdBy,
		UpdatedBy:     createdBy,
		CreatedAt:     now,
		UpdatedAt:     now,
	}
}

// —— Store 门面（包级实现见 store_impl_hprofile.go）——

// ListHarnessProfilesFilter 列表过滤（Status/Harness/Query + 分页）。
type ListHarnessProfilesFilter struct {
	Status  string
	Harness string
	Query   string
	Limit   int
	Offset  int
}

// HarnessProfileUpdate 工作副本更新集（slug 不可变）。
type HarnessProfileUpdate struct {
	Name          string
	Description   string
	Harness       string
	ExecutionJSON string
	Model         string
	SchemaVersion string
	Dirty         bool
	UpdatedBy     string
}

// CreateHarnessProfile 创建草稿（slug 同租户唯一；冲突 ErrConflict）。
func (s *Store) CreateHarnessProfile(ctx context.Context, hp *HarnessProfile) error {
	return createHarnessProfile(s, ctx, hp)
}

// GetHarnessProfile 按 ID 查询。
func (s *Store) GetHarnessProfile(ctx context.Context, id string) (*HarnessProfile, error) {
	return getHarnessProfile(s, ctx, id)
}

// GetHarnessProfileBySlug 按 slug 查询。
func (s *Store) GetHarnessProfileBySlug(ctx context.Context, slug string) (*HarnessProfile, error) {
	return getHarnessProfileBySlug(s, ctx, slug)
}

// ListHarnessProfiles 过滤列表（updated_at DESC）。
func (s *Store) ListHarnessProfiles(ctx context.Context, f ListHarnessProfilesFilter) ([]HarnessProfile, int64, error) {
	return listHarnessProfiles(s, ctx, f)
}

// UpdateHarnessProfile 更新工作副本（slug 不可变）。
func (s *Store) UpdateHarnessProfile(ctx context.Context, id string, u HarnessProfileUpdate) error {
	return updateHarnessProfile(s, ctx, id, u)
}

// SoftDeleteHarnessProfile 软删除（status=disabled；引用它的 Bot 在运行期
// fail-closed，绑定语义与 Bot 不同——profile 没有 bindings 表）。
func (s *Store) SoftDeleteHarnessProfile(ctx context.Context, id string) error {
	return softDeleteHarnessProfile(s, ctx, id)
}

// PublishHarnessProfileVersion 发布新版本（expectedCurrent CAS；并发发布一胜一
// ErrConflict，版本号不跳号）。
func (s *Store) PublishHarnessProfileVersion(ctx context.Context, profileID string,
	expectedCurrent int, configJSON, note, createdBy string) (*HarnessProfileVersion, error) {
	return publishHarnessProfileVersion(s, ctx, profileID, expectedCurrent, configJSON, note, createdBy, nil)
}

// PublishHarnessProfileVersionWithCopy 发布新版本 + 同事务同步工作副本派生列
// （P2-3③ 同款回滚原子性）：copy 非 nil 时其列（name/description/harness/
// execution_json/model/schema_version/updated_by）与快照、指针在同一事务落库——
// 回滚（发布历史配置）一步到位；原「先 UpdateHarnessProfile 再 Publish」两步在
// CAS 失败时留下「工作副本已改写、head 未动」的分叉态。
func (s *Store) PublishHarnessProfileVersionWithCopy(ctx context.Context, profileID string,
	expectedCurrent int, configJSON, note, createdBy string,
	copy *HarnessProfileUpdate) (*HarnessProfileVersion, error) {
	return publishHarnessProfileVersion(s, ctx, profileID, expectedCurrent, configJSON, note, createdBy, copy)
}

// ListHarnessProfileVersions 版本历史（新→旧，分页）。
func (s *Store) ListHarnessProfileVersions(ctx context.Context, profileID string, limit, offset int) ([]HarnessProfileVersion, int64, error) {
	return listHarnessProfileVersions(s, ctx, profileID, limit, offset)
}

// GetHarnessProfileVersion 指定版本快照；不存在返回 ErrNotFound。
func (s *Store) GetHarnessProfileVersion(ctx context.Context, profileID string, version int) (*HarnessProfileVersion, error) {
	return getHarnessProfileVersion(s, ctx, profileID, version)
}
