// service_reviewbot_dto.go —— ReviewBot 配置 ↔ 存储 ↔ IDL 投影与信任锚点校验。
package service

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"

	argus "github.com/yi-nology/argus/biz/model/argus"
	"github.com/yi-nology/argus/internal/bot"
	"github.com/yi-nology/argus/internal/plugin"
	"github.com/yi-nology/argus/internal/storage"
)

// reviewBotAdminDeny 写面拒绝留痕（可读原因由调用方返回）。
func reviewBotAdminDeny(s *Service, ctx context.Context, action, subject string) {
	authzDeniedMetric(ctx, "reviewbot."+action)
	s.log().Warn("argus.reviewbot.denied", "action", action, "subject", subject,
		"token_fp", TokenFPFromContext(ctx))
}

// reviewBotParseConfig 严格解析配置体（未知字段/越界/词表非法一律拒绝）。
func reviewBotParseConfig(body []byte) (bot.Config, error) {
	cfg, err := bot.ParseConfig(body)
	if err != nil {
		return bot.Config{}, err
	}
	cfg.Normalize()
	if err := cfg.Validate(); err != nil {
		return bot.Config{}, err
	}
	return cfg, nil
}

// reviewBotValidateHarness 信任锚点：harness 必须已装配、生效启用、支持角色
// 所需技能；delegated 不接受 builtin（builtin 无 envelope 输出契约）。
func reviewBotValidateHarness(s *Service, ctx context.Context, cfg bot.Config) (int, string) {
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
		s.log().Warn("argus.reviewbot.overrides_read_failed", "error", err.Error())
	} else {
		overrides = m
	}
	if !effectiveAgentEnabled(reg, overrides) {
		return http.StatusConflict, fmt.Sprintf("harness %q 已停用（可在 /agents 启用）", cfg.Harness)
	}
	need := reviewBotRoleSkill(cfg.Role)
	if len(reg.Manifest.Skills) > 0 && !slices.Contains(reg.Manifest.Skills, need) {
		return http.StatusBadRequest, fmt.Sprintf("harness %q 不支持角色 %q（需要 skill %s）",
			cfg.Harness, cfg.Role, need)
	}
	if cfg.EffectiveExecutionMode() == bot.ExecutionDelegated && reg.Manifest.Kind == plugin.KindBuiltin {
		return http.StatusBadRequest, "delegated 模式需要外部 Harness 适配器（builtin 插件不支持 envelope）"
	}
	// 设计 §10.3：sandbox 只能收窄；当前插件执行面没有写/网络权限接线，
	// 只接受 readonly（留空取默认 readonly），其余一律 fail-closed 拒绝。
	if sb := cfg.Execution.EffectiveSandbox(); sb != bot.SandboxReadonly {
		return http.StatusConflict, "当前部署仅允许 readonly 沙箱（execution.sandbox 写/网络权限未接线）"
	}
	// 设计 §10.3：model 覆盖只在 Harness 支持时生效；当前无适配器支持，
	// 非空即拒绝（不静默忽略）。
	if strings.TrimSpace(cfg.Model) != "" {
		return http.StatusBadRequest, "当前 Harness 不支持 model 覆盖（V12 未接线），请将 model 留空"
	}
	return 0, ""
}

// reviewBotRoleSkill 角色 → 插件技能词表（requirement 走需求验收，其余 code-review）。
func reviewBotRoleSkill(role string) string {
	if role == bot.RoleRequirement {
		return plugin.SkillRequirementCompliance
	}
	return plugin.SkillCodeReview
}

// reviewBotConfigFromStorage 存储行还原配置（JSON 列空 = 零值；不校验，
// 由调用方决定 Validate 时机）。
func reviewBotConfigFromStorage(rb *storage.ReviewBot) (bot.Config, error) {
	cfg := bot.Config{
		SchemaVersion: rb.SchemaVersion,
		Slug:          rb.Slug,
		Name:          rb.Name,
		Description:   rb.Description,
		Role:          rb.Role,
		Harness:       rb.Harness,
		ExecutionMode: rb.ExecutionMode,
		GateMode:      rb.GateMode,
		Instructions:  rb.Instructions,
		Model:         rb.Model,
	}
	for _, item := range []struct {
		raw  string
		dest any
	}{
		{rb.SkillRefsJSON, &cfg.SkillRefs},
		{rb.TriggersJSON, &cfg.Triggers},
		{rb.ExecutionJSON, &cfg.Execution},
	} {
		if strings.TrimSpace(item.raw) == "" {
			continue
		}
		if err := json.Unmarshal([]byte(item.raw), item.dest); err != nil {
			return bot.Config{}, fmt.Errorf("存储配置 JSON 非法: %w", err)
		}
	}
	cfg.Normalize()
	return cfg, nil
}

// reviewBotStorageFromConfig 配置 → 新建草稿行。
func reviewBotStorageFromConfig(cfg bot.Config, actor string) *storage.ReviewBot {
	rb := storage.NewReviewBot(actor)
	applyReviewBotConfig(rb, cfg)
	return rb
}

// reviewBotUpdateFromConfig 配置 → 整字段更新载荷。
func reviewBotUpdateFromConfig(cfg bot.Config, dirty bool, actor string) storage.ReviewBotUpdate {
	skillJSON, _ := json.Marshal(cfg.SkillRefs)
	triggersJSON, _ := json.Marshal(cfg.Triggers)
	execJSON, _ := json.Marshal(cfg.Execution)
	return storage.ReviewBotUpdate{
		Name:          cfg.Name,
		Description:   cfg.Description,
		Role:          cfg.Role,
		Harness:       cfg.Harness,
		ExecutionMode: cfg.EffectiveExecutionMode(),
		GateMode:      cfg.EffectiveGateMode(),
		Instructions:  cfg.Instructions,
		SkillRefsJSON: string(skillJSON),
		TriggersJSON:  string(triggersJSON),
		ExecutionJSON: string(execJSON),
		Model:         cfg.Model,
		SchemaVersion: cfg.SchemaVersion,
		Dirty:         dirty,
		UpdatedBy:     actor,
	}
}

func applyReviewBotConfig(rb *storage.ReviewBot, cfg bot.Config) {
	skillJSON, _ := json.Marshal(cfg.SkillRefs)
	triggersJSON, _ := json.Marshal(cfg.Triggers)
	execJSON, _ := json.Marshal(cfg.Execution)
	rb.Slug = cfg.Slug
	rb.Name = cfg.Name
	rb.Description = cfg.Description
	rb.Role = cfg.Role
	rb.Harness = cfg.Harness
	rb.ExecutionMode = cfg.EffectiveExecutionMode()
	rb.GateMode = cfg.EffectiveGateMode()
	rb.Instructions = cfg.Instructions
	rb.SkillRefsJSON = string(skillJSON)
	rb.TriggersJSON = string(triggersJSON)
	rb.ExecutionJSON = string(execJSON)
	rb.Model = cfg.Model
	rb.SchemaVersion = cfg.SchemaVersion
}

// reviewBotCanonicalJSON 规范化快照（Normalize + Validate + 稳定字段序）。
func reviewBotCanonicalJSON(cfg bot.Config) (string, error) {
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

// toIDLReviewBot 存储行 → IDL 投影。
func toIDLReviewBot(rb *storage.ReviewBot) (*argus.ReviewBot, error) {
	cfg, err := reviewBotConfigFromStorage(rb)
	if err != nil {
		return nil, err
	}
	out := &argus.ReviewBot{
		ID:             rb.ID,
		Slug:           rb.Slug,
		Name:           rb.Name,
		Status:         rb.Status,
		Role:           rb.Role,
		Harness:        rb.Harness,
		ExecutionMode:  cfg.EffectiveExecutionMode(),
		GateMode:       cfg.EffectiveGateMode(),
		SkillRefs:      cfg.SkillRefs,
		CurrentVersion: int32(rb.CurrentVersion),
		Dirty:          rb.Dirty,
		SchemaVersion:  strPtr(rb.SchemaVersion),
		Triggers:       &argus.BotTriggers{Paths: cfg.Triggers.Paths, Labels: cfg.Triggers.Labels, Events: cfg.Triggers.Events},
		Execution: &argus.BotExecution{
			TimeoutSeconds: i32Ptr(cfg.Execution.EffectiveTimeoutSeconds()),
			Sandbox:        strPtr(cfg.Execution.EffectiveSandbox()),
			MaxReviewN:     i32Ptr(cfg.Execution.EffectiveMaxReviewN()),
		},
	}
	if cfg.Description != "" {
		out.Description = strPtr(cfg.Description)
	}
	if cfg.Instructions != "" {
		out.Instructions = strPtr(cfg.Instructions)
	}
	if cfg.Model != "" {
		out.Model = strPtr(cfg.Model)
	}
	if rb.CreatedBy != "" {
		out.CreatedBy = strPtr(rb.CreatedBy)
	}
	if rb.UpdatedBy != "" {
		out.UpdatedBy = strPtr(rb.UpdatedBy)
	}
	if !rb.CreatedAt.IsZero() {
		out.CreatedAt = i64Ptr(rb.CreatedAt.Unix())
	}
	if !rb.UpdatedAt.IsZero() {
		out.UpdatedAt = i64Ptr(rb.UpdatedAt.Unix())
	}
	return out, nil
}

// toIDLReviewBotVersion 版本行 → IDL 投影。
func toIDLReviewBotVersion(v *storage.ReviewBotVersion) *argus.ReviewBotVersion {
	out := &argus.ReviewBotVersion{Version: int32(v.Version)}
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

// toIDLBotTemplate 内置模板 → IDL 投影。
func toIDLBotTemplate(t bot.Template) *argus.BotTemplate {
	out := &argus.BotTemplate{
		Key:       t.Key,
		Name:      t.Name,
		Role:      t.Role,
		GateMode:  t.GateMode,
		SkillRefs: t.SkillRefs,
		Triggers:  &argus.BotTriggers{Paths: t.Triggers.Paths, Labels: t.Triggers.Labels, Events: t.Triggers.Events},
	}
	if t.Description != "" {
		out.Description = strPtr(t.Description)
	}
	if t.Instructions != "" {
		out.Instructions = strPtr(t.Instructions)
	}
	return out
}

// toIDLReviewBotBinding 绑定行 → IDL 投影。
func toIDLReviewBotBinding(b *storage.ReviewBotBinding) *argus.ReviewBotBinding {
	out := &argus.ReviewBotBinding{
		ID:       b.ID,
		BotID:    b.BotID,
		Platform: b.Platform,
		Owner:    b.Owner,
		Repo:     b.Repo,
		Enabled:  b.Enabled,
		Priority: int32(b.Priority),
	}
	if !b.CreatedAt.IsZero() {
		out.CreatedAt = i64Ptr(b.CreatedAt.Unix())
	}
	return out
}

func i32Ptr(v int) *int32 {
	x := int32(v)
	return &x
}

func i64Ptr(v int64) *int64 { return &v }
