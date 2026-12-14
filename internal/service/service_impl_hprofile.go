// service_impl_hprofile.go —— HarnessProfile 包级实现（V13.3）。
//
// 信任边界与 /bots、/workflows 同范式：harness 必须已装配且生效启用；
// sandbox 只接受 readonly（写/网络未接线）；model 为协议保留位——非空一律
// 拒绝（不静默忽略）。发布是最后一闸（防 DB 直改绕过 create/update）。
package service

import (
	"context"
	"errors"
	"net/http"
	"strings"

	argus "github.com/yi-nology/argus/biz/model/argus"
	"github.com/yi-nology/argus/internal/hprofile"
	"github.com/yi-nology/argus/internal/storage"
)

func createHarnessProfileSvc(s *Service, ctx context.Context, body []byte) (any, int) {
	if !canManage(ctx) {
		harnessProfileAdminDeny(s, ctx, "create", "")
		return apiErr("需要平台管理权（admin）"), http.StatusForbidden
	}
	cfg, err := hprofile.ParseConfig(body)
	if err != nil {
		return apiErr(err.Error()), http.StatusBadRequest
	}
	cfg.Normalize()
	if status, msg := harnessProfileValidateHarness(s, ctx, cfg); status != 0 {
		return apiErr(msg), status
	}
	actor := TokenFPFromContext(ctx)
	hp := harnessProfileStorageFromConfig(cfg, actor)
	if err := s.Store.CreateHarnessProfile(ctx, hp); err != nil {
		if errors.Is(err, storage.ErrConflict) {
			return apiErr("slug 已被占用（同租户 profile 或已删除 profile 的历史保留）"), http.StatusConflict
		}
		s.log().Error("argus.hprofile.create_failed", "error", err.Error())
		return apiErr("创建 HarnessProfile 失败（内部错误）"), http.StatusInternalServerError
	}
	s.audit(ctx, "harnessprofile.create", "profile_id", hp.ID, "slug", hp.Slug, "harness", hp.Harness)
	dto, perr := harnessProfileProjectDTO(s, hp)
	if perr != 0 {
		return apiErr("创建成功但读取配置失败（内部错误）"), perr
	}
	return &argus.CreateHarnessProfileResponse{Profile: dto}, http.StatusOK
}

func updateHarnessProfileSvc(s *Service, ctx context.Context, profileID string, body []byte) (any, int) {
	if !canManage(ctx) {
		harnessProfileAdminDeny(s, ctx, "update", profileID)
		return apiErr("需要平台管理权（admin）"), http.StatusForbidden
	}
	if strings.TrimSpace(profileID) == "" {
		return apiErr("profileId 不能为空"), http.StatusBadRequest
	}
	hp, err := s.Store.GetHarnessProfile(ctx, profileID)
	if err != nil {
		return harnessProfileGetErr(s, err)
	}
	cfg, err := hprofile.ParseConfig(body)
	if err != nil {
		return apiErr(err.Error()), http.StatusBadRequest
	}
	cfg.Normalize()
	if cfg.Slug != hp.Slug {
		return apiErr("slug 不可变更（如需新 slug 请克隆/重建）"), http.StatusBadRequest
	}
	if status, msg := harnessProfileValidateHarness(s, ctx, cfg); status != 0 {
		return apiErr(msg), status
	}
	dirty := false
	if hp.CurrentVersion > 0 {
		if latest, verr := s.Store.GetHarnessProfileVersion(ctx, hp.ID, hp.CurrentVersion); verr == nil {
			canonical, cerr := harnessProfileCanonicalJSON(cfg)
			if cerr != nil {
				return apiErr(cerr.Error()), http.StatusBadRequest
			}
			dirty = canonical != latest.ConfigJSON
		} else if !errors.Is(verr, storage.ErrNotFound) {
			s.log().Error("argus.hprofile.version_read_failed", "profile_id", hp.ID, "error", verr.Error())
			return apiErr("读取当前版本失败（内部错误）"), http.StatusInternalServerError
		} else {
			dirty = true
		}
	}
	actor := TokenFPFromContext(ctx)
	if err := s.Store.UpdateHarnessProfile(ctx, hp.ID, harnessProfileUpdateFromConfig(cfg, dirty, actor)); err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			return apiErr("HarnessProfile 不存在"), http.StatusNotFound
		}
		s.log().Error("argus.hprofile.update_failed", "profile_id", hp.ID, "error", err.Error())
		return apiErr("更新 HarnessProfile 失败（内部错误）"), http.StatusInternalServerError
	}
	s.audit(ctx, "harnessprofile.update", "profile_id", hp.ID, "slug", cfg.Slug, "dirty", dirty)
	fresh, err := s.Store.GetHarnessProfile(ctx, hp.ID)
	if err != nil {
		return apiErr("更新成功但读取失败（内部错误）"), http.StatusInternalServerError
	}
	dto, perr := harnessProfileProjectDTO(s, fresh)
	if perr != 0 {
		return apiErr("更新成功但读取配置失败（内部错误）"), perr
	}
	return &argus.UpdateHarnessProfileResponse{Profile: dto}, http.StatusOK
}

func getHarnessProfileSvc(s *Service, ctx context.Context, profileID string) (any, int) {
	if strings.TrimSpace(profileID) == "" {
		return apiErr("profileId 不能为空"), http.StatusBadRequest
	}
	hp, err := s.Store.GetHarnessProfile(ctx, profileID)
	if err != nil {
		return harnessProfileGetErr(s, err)
	}
	dto, perr := harnessProfileProjectDTO(s, hp)
	if perr != 0 {
		return apiErr("读取配置失败（内部错误）"), perr
	}
	return &argus.GetHarnessProfileResponse{Profile: dto}, http.StatusOK
}

func listHarnessProfilesSvc(s *Service, ctx context.Context, req *argus.ListHarnessProfilesRequest) (any, int) {
	f := storage.ListHarnessProfilesFilter{
		Status:  req.GetStatus(),
		Harness: req.GetHarness(),
		Query:   req.GetQuery(),
		Limit:   int(req.GetLimit()),
		Offset:  int(req.GetOffset()),
	}
	rows, total, err := s.Store.ListHarnessProfiles(ctx, f)
	if err != nil {
		s.log().Error("argus.hprofile.list_failed", "error", err.Error())
		return apiErr("查询 HarnessProfile 列表失败（内部错误）"), http.StatusInternalServerError
	}
	out := &argus.ListHarnessProfilesResponse{Profiles: make([]*argus.HarnessProfile, 0, len(rows)), Total: total}
	for i := range rows {
		dto, derr := toIDLHarnessProfile(&rows[i])
		if derr != nil {
			return apiErr("读取配置失败（内部错误）"), http.StatusInternalServerError
		}
		out.Profiles = append(out.Profiles, dto)
	}
	return out, http.StatusOK
}

func deleteHarnessProfileSvc(s *Service, ctx context.Context, profileID string) (any, int) {
	if !canManage(ctx) {
		harnessProfileAdminDeny(s, ctx, "delete", profileID)
		return apiErr("需要平台管理权（admin）"), http.StatusForbidden
	}
	if strings.TrimSpace(profileID) == "" {
		return apiErr("profileId 不能为空"), http.StatusBadRequest
	}
	if err := s.Store.SoftDeleteHarnessProfile(ctx, profileID); err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			return apiErr("HarnessProfile 不存在"), http.StatusNotFound
		}
		s.log().Error("argus.hprofile.delete_failed", "profile_id", profileID, "error", err.Error())
		return apiErr("删除 HarnessProfile 失败（内部错误）"), http.StatusInternalServerError
	}
	s.audit(ctx, "harnessprofile.delete", "profile_id", profileID)
	return &argus.DeleteHarnessProfileResponse{Deleted: true}, http.StatusOK
}

func publishHarnessProfileSvc(s *Service, ctx context.Context, profileID, note string) (any, int) {
	if !canManage(ctx) {
		harnessProfileAdminDeny(s, ctx, "publish", profileID)
		return apiErr("需要平台管理权（admin）"), http.StatusForbidden
	}
	if strings.TrimSpace(profileID) == "" {
		return apiErr("profileId 不能为空"), http.StatusBadRequest
	}
	note = strings.TrimSpace(note)
	if len(note) > harnessProfileNoteMaxBytes {
		return apiErr("note 超过 255 字节"), http.StatusBadRequest
	}
	hp, err := s.Store.GetHarnessProfile(ctx, profileID)
	if err != nil {
		return harnessProfileGetErr(s, err)
	}
	cfg, err := harnessProfileConfigFromStorage(hp)
	if err != nil {
		return apiErr("存储配置非法（内部错误）"), http.StatusInternalServerError
	}
	// 发布是最后一闸：harness 生效值/沙箱/保留位在发布时再校验一次。
	if status, msg := harnessProfileValidateHarness(s, ctx, cfg); status != 0 {
		return apiErr(msg), status
	}
	cfgJSON, err := harnessProfileCanonicalJSON(cfg)
	if err != nil {
		return apiErr("配置校验失败：" + err.Error()), http.StatusBadRequest
	}
	actor := TokenFPFromContext(ctx)
	v, err := s.Store.PublishHarnessProfileVersion(ctx, hp.ID, hp.CurrentVersion, cfgJSON, note, actor)
	if err != nil {
		if errors.Is(err, storage.ErrConflict) {
			return apiErr("版本已变化（并发发布），请刷新后重试"), http.StatusConflict
		}
		s.log().Error("argus.hprofile.publish_failed", "profile_id", hp.ID, "error", err.Error())
		return apiErr("发布 HarnessProfile 失败（内部错误）"), http.StatusInternalServerError
	}
	s.audit(ctx, "harnessprofile.publish", "profile_id", hp.ID,
		"from_version", hp.CurrentVersion, "to_version", v.Version)
	fresh, err := s.Store.GetHarnessProfile(ctx, hp.ID)
	if err != nil {
		return apiErr("发布成功但读取失败（内部错误）"), http.StatusInternalServerError
	}
	return &argus.PublishHarnessProfileResponse{Profile: mustProjectProfile(fresh), Version: toIDLHarnessProfileVersion(v)}, http.StatusOK
}

func rollbackHarnessProfileSvc(s *Service, ctx context.Context, profileID string, version int, note string) (any, int) {
	if !canManage(ctx) {
		harnessProfileAdminDeny(s, ctx, "rollback", profileID)
		return apiErr("需要平台管理权（admin）"), http.StatusForbidden
	}
	if strings.TrimSpace(profileID) == "" {
		return apiErr("profileId 不能为空"), http.StatusBadRequest
	}
	if version <= 0 {
		return apiErr("version 必须为正整数"), http.StatusBadRequest
	}
	note = strings.TrimSpace(note)
	if len(note) > harnessProfileNoteMaxBytes {
		return apiErr("note 超过 255 字节"), http.StatusBadRequest
	}
	hp, err := s.Store.GetHarnessProfile(ctx, profileID)
	if err != nil {
		return harnessProfileGetErr(s, err)
	}
	snap, err := s.Store.GetHarnessProfileVersion(ctx, hp.ID, version)
	if err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			return apiErr("目标版本不存在"), http.StatusNotFound
		}
		return apiErr("查询版本失败（内部错误）"), http.StatusInternalServerError
	}
	cfg, err := hprofile.ParseConfig([]byte(snap.ConfigJSON))
	if err != nil {
		return apiErr("版本快照非法：" + err.Error()), http.StatusConflict
	}
	cfg.Normalize()
	if status, msg := harnessProfileValidateHarness(s, ctx, cfg); status != 0 {
		return apiErr("目标版本 harness 当前不可用：" + msg), status
	}
	actor := TokenFPFromContext(ctx)
	cfgJSON, err := harnessProfileCanonicalJSON(cfg)
	if err != nil {
		return apiErr("配置校验失败：" + err.Error()), http.StatusBadRequest
	}
	// 单事务回滚（P2-3③ 同款）：工作副本派生列与快照/指针同事务落库——
	// 原「先 UpdateHarnessProfile 再 Publish」两步在 CAS 失败时留下
	// 「工作副本已改写、head 未动」的分叉态（第一步还绕过发布面校验）。
	copyUpd := harnessProfileUpdateFromConfig(cfg, false, actor)
	v, err := s.Store.PublishHarnessProfileVersionWithCopy(ctx, hp.ID, hp.CurrentVersion, cfgJSON, note, actor, &copyUpd)
	if err != nil {
		if errors.Is(err, storage.ErrConflict) {
			return apiErr("版本已变化（并发发布），请刷新后重试"), http.StatusConflict
		}
		s.log().Error("argus.hprofile.rollback_failed", "profile_id", hp.ID, "error", err.Error())
		return apiErr("回滚 HarnessProfile 失败（内部错误）"), http.StatusInternalServerError
	}
	s.audit(ctx, "harnessprofile.rollback", "profile_id", hp.ID,
		"from_version", hp.CurrentVersion, "rollback_to", version, "to_version", v.Version)
	fresh, err := s.Store.GetHarnessProfile(ctx, hp.ID)
	if err != nil {
		return apiErr("回滚成功但读取失败（内部错误）"), http.StatusInternalServerError
	}
	return &argus.RollbackHarnessProfileResponse{Profile: mustProjectProfile(fresh), Version: toIDLHarnessProfileVersion(v)}, http.StatusOK
}

func listHarnessProfileVersionsSvc(s *Service, ctx context.Context, req *argus.ListHarnessProfileVersionsRequest) (any, int) {
	if req == nil || strings.TrimSpace(req.GetProfileId()) == "" {
		return apiErr("profileId 不能为空"), http.StatusBadRequest
	}
	rows, total, err := s.Store.ListHarnessProfileVersions(ctx, req.GetProfileId(), int(req.GetLimit()), int(req.GetOffset()))
	if err != nil {
		s.log().Error("argus.hprofile.versions_failed", "error", err.Error())
		return apiErr("查询版本历史失败（内部错误）"), http.StatusInternalServerError
	}
	out := &argus.ListHarnessProfileVersionsResponse{
		Versions: make([]*argus.HarnessProfileVersion, 0, len(rows)),
		Total:    total,
	}
	for i := range rows {
		out.Versions = append(out.Versions, toIDLHarnessProfileVersion(&rows[i]))
	}
	return out, http.StatusOK
}
