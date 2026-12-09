// service_hprofile.go —— HarnessProfileService 导出方法（HTTP handler 入口）
// 与 IDL 投影转换。包级实现见 service_impl_hprofile.go。
package service

import (
	"context"

	argus "github.com/yi-nology/argus/biz/model/argus"
	"github.com/yi-nology/argus/internal/storage"
)

// CreateHarnessProfile 创建草稿（POST /harness-profiles）。
func (s *Service) CreateHarnessProfile(ctx context.Context, body []byte) (any, int) {
	return createHarnessProfileSvc(s, ctx, body)
}

// UpdateHarnessProfile 更新工作副本（PUT /harness-profiles/:profileId）。
func (s *Service) UpdateHarnessProfile(ctx context.Context, profileID string, body []byte) (any, int) {
	return updateHarnessProfileSvc(s, ctx, profileID, body)
}

// GetHarnessProfile 详情（GET /harness-profiles/:profileId）。
func (s *Service) GetHarnessProfile(ctx context.Context, profileID string) (any, int) {
	return getHarnessProfileSvc(s, ctx, profileID)
}

// ListHarnessProfiles 列表（GET /harness-profiles）。
func (s *Service) ListHarnessProfiles(ctx context.Context, req *argus.ListHarnessProfilesRequest) (any, int) {
	return listHarnessProfilesSvc(s, ctx, req)
}

// DeleteHarnessProfile 软删除（DELETE /harness-profiles/:profileId）。
func (s *Service) DeleteHarnessProfile(ctx context.Context, profileID string) (any, int) {
	return deleteHarnessProfileSvc(s, ctx, profileID)
}

// PublishHarnessProfile 发布新版本（POST /harness-profiles/:profileId/publish）。
func (s *Service) PublishHarnessProfile(ctx context.Context, profileID, note string) (any, int) {
	return publishHarnessProfileSvc(s, ctx, profileID, note)
}

// RollbackHarnessProfile 回滚到指定版本并发布（POST /harness-profiles/:profileId/rollback）。
func (s *Service) RollbackHarnessProfile(ctx context.Context, profileID string, version int, note string) (any, int) {
	return rollbackHarnessProfileSvc(s, ctx, profileID, version, note)
}

// ListHarnessProfileVersions 版本历史（GET /harness-profiles/:profileId/versions）。
func (s *Service) ListHarnessProfileVersions(ctx context.Context, req *argus.ListHarnessProfileVersionsRequest) (any, int) {
	return listHarnessProfileVersionsSvc(s, ctx, req)
}

// toIDLHarnessProfile profile 行 → IDL 投影（执行画像展开为生效值）。
func toIDLHarnessProfile(hp *storage.HarnessProfile) (*argus.HarnessProfile, error) {
	cfg, err := harnessProfileConfigFromStorage(hp)
	if err != nil {
		return nil, err
	}
	out := &argus.HarnessProfile{
		ID:             hp.ID,
		Slug:           hp.Slug,
		Name:           hp.Name,
		Status:         hp.Status,
		Harness:        hp.Harness,
		CurrentVersion: int32(hp.CurrentVersion),
		Dirty:          hp.Dirty,
		SchemaVersion:  hp.SchemaVersion,
		ExecutionJSON:  strPtr(hp.ExecutionJSON),
		Model:          strPtr(cfg.Model),
	}
	if hp.Description != "" {
		out.Description = strPtr(hp.Description)
	}
	if hp.CreatedBy != "" {
		out.CreatedBy = strPtr(hp.CreatedBy)
	}
	if hp.UpdatedBy != "" {
		out.UpdatedBy = strPtr(hp.UpdatedBy)
	}
	if !hp.CreatedAt.IsZero() {
		out.CreatedAt = i64Ptr(hp.CreatedAt.Unix())
	}
	if !hp.UpdatedAt.IsZero() {
		out.UpdatedAt = i64Ptr(hp.UpdatedAt.Unix())
	}
	return out, nil
}

// toIDLHarnessProfileVersion 版本行 → IDL 投影。
func toIDLHarnessProfileVersion(v *storage.HarnessProfileVersion) *argus.HarnessProfileVersion {
	out := &argus.HarnessProfileVersion{Version: int32(v.Version)}
	if v.Note != "" {
		out.Note = strPtr(v.Note)
	}
	if v.ConfigJSON != "" {
		out.ConfigJSON = strPtr(v.ConfigJSON)
	}
	if v.CreatedBy != "" {
		out.CreatedBy = strPtr(v.CreatedBy)
	}
	if !v.CreatedAt.IsZero() {
		out.CreatedAt = i64Ptr(v.CreatedAt.Unix())
	}
	return out
}
