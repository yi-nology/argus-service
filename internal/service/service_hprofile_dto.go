// service_hprofile_dto.go —— HarnessProfile 的配置/存储互转、信任锚点与
// 响应壳辅助（CRUD 实现见 service_impl_hprofile.go）。
package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	argus "github.com/yi-nology/argus/biz/model/argus"
	"github.com/yi-nology/argus/internal/hprofile"
	"github.com/yi-nology/argus/internal/plugin"
	"github.com/yi-nology/argus/internal/storage"
)

const harnessProfileNoteMaxBytes = 255

func harnessProfileAdminDeny(s *Service, ctx context.Context, action, profileID string) {
	s.audit(ctx, "harnessprofile.deny", "action", action, "profile_id", profileID)
}

// harnessProfileConfigFromStorage 存储行还原配置（JSON 列空 = 零值；不校验）。
func harnessProfileConfigFromStorage(hp *storage.HarnessProfile) (hprofile.Config, error) {
	cfg := hprofile.Config{
		SchemaVersion: hp.SchemaVersion,
		Slug:          hp.Slug,
		Name:          hp.Name,
		Description:   hp.Description,
		Harness:       hp.Harness,
		Model:         hp.Model,
	}
	if raw := strings.TrimSpace(hp.ExecutionJSON); raw != "" {
		if err := json.Unmarshal([]byte(raw), &cfg.Execution); err != nil {
			return hprofile.Config{}, fmt.Errorf("存储配置 JSON 非法: %w", err)
		}
	}
	cfg.Normalize()
	return cfg, nil
}

// harnessProfileStorageFromConfig 配置 → 新建草稿行。
func harnessProfileStorageFromConfig(cfg hprofile.Config, actor string) *storage.HarnessProfile {
	hp := storage.NewHarnessProfile(actor)
	applyHarnessProfileConfig(hp, cfg)
	return hp
}

// harnessProfileUpdateFromConfig 配置 → 整字段更新载荷（slug 不可变）。
func harnessProfileUpdateFromConfig(cfg hprofile.Config, dirty bool, actor string) storage.HarnessProfileUpdate {
	execJSON, _ := json.Marshal(cfg.Execution)
	return storage.HarnessProfileUpdate{
		Name:          cfg.Name,
		Description:   cfg.Description,
		Harness:       cfg.Harness,
		ExecutionJSON: string(execJSON),
		Model:         cfg.Model,
		SchemaVersion: cfg.SchemaVersion,
		Dirty:         dirty,
		UpdatedBy:     actor,
	}
}

func applyHarnessProfileConfig(hp *storage.HarnessProfile, cfg hprofile.Config) {
	execJSON, _ := json.Marshal(cfg.Execution)
	hp.Slug = cfg.Slug
	hp.Name = cfg.Name
	hp.Description = cfg.Description
	hp.Harness = cfg.Harness
	hp.ExecutionJSON = string(execJSON)
	hp.Model = cfg.Model
	hp.SchemaVersion = cfg.SchemaVersion
}

// harnessProfileCanonicalJSON 规范化快照（Normalize + Validate + 稳定字段序）。
func harnessProfileCanonicalJSON(cfg hprofile.Config) (string, error) {
	cfg.Normalize()
	if err := cfg.Validate(); err != nil {
		return "", err
	}
	b, err := json.Marshal(cfg)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// harnessProfileValidateHarness 信任锚点：harness 必须已装配且生效启用
// （与 bot 同源；profile 无角色/技能语义，不做 skill 匹配）。
// sandbox 只接受 readonly；model 非空拒绝（V13 未接线）。
func harnessProfileValidateHarness(s *Service, ctx context.Context, cfg hprofile.Config) (int, string) {
	if s.Registry == nil {
		return http.StatusInternalServerError, "插件登记簿未装配"
	}
	reg, ok := s.Registry.Get(cfg.Harness)
	if !ok {
		return http.StatusBadRequest, fmt.Sprintf("harness %q 未装配（只能引用 plugins.yaml 已声明插件）", cfg.Harness)
	}
	if reg.Unavailable {
		return http.StatusConflict, "harness 装配期不可用：" + reg.UnavailableReason
	}
	overrides := map[string]bool{}
	if m, err := s.Store.GetPluginOverrides(ctx); err != nil {
		s.log().Warn("argus.hprofile.overrides_read_failed", "error", err.Error())
	} else {
		overrides = m
	}
	if !effectiveAgentEnabled(reg, overrides) {
		return http.StatusConflict, fmt.Sprintf("harness %q 已停用（可在 /agents 启用）", cfg.Harness)
	}
	_ = plugin.KindBuiltin // 保持 plugin 依赖语义（与 bot 锚点同源演化位）
	if sb := cfg.Execution.EffectiveSandbox(); sb != "readonly" {
		return http.StatusConflict, "当前部署仅允许 readonly 沙箱（execution.sandbox 写/网络权限未接线）"
	}
	if strings.TrimSpace(cfg.Model) != "" {
		return http.StatusBadRequest, "当前 Harness 不支持 model 覆盖（V13 未接线），请将 model 留空"
	}
	return 0, ""
}

// harnessProfileGetErr 读取失败分流（NotFound → 404）。
func harnessProfileGetErr(s *Service, err error) (any, int) {
	if errors.Is(err, storage.ErrNotFound) {
		return apiErr("HarnessProfile 不存在"), http.StatusNotFound
	}
	s.log().Error("argus.hprofile.get_failed", "error", err.Error())
	return apiErr("查询 HarnessProfile 失败（内部错误）"), http.StatusInternalServerError
}

// harnessProfileProjectDTO 行 → DTO（转换失败按内部错误；调用方包响应壳）。
func harnessProfileProjectDTO(s *Service, hp *storage.HarnessProfile) (*argus.HarnessProfile, int) {
	dto, err := toIDLHarnessProfile(hp)
	if err != nil {
		s.log().Error("argus.hprofile.project_failed", "profile_id", hp.ID, "error", err.Error())
		return nil, http.StatusInternalServerError
	}
	return dto, 0
}

// mustProjectProfile 发布/回滚响应的 profile 投影（存储行由本服务写定，转换
// 失败属编程错误——降级为空壳不炸整响应）。
func mustProjectProfile(hp *storage.HarnessProfile) *argus.HarnessProfile {
	dto, err := toIDLHarnessProfile(hp)
	if err != nil {
		return &argus.HarnessProfile{ID: hp.ID, Slug: hp.Slug, Name: hp.Name, Status: hp.Status}
	}
	return dto
}
