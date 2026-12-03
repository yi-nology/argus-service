// service_impl_platforms.go —— 平台账户管理面（v8.11.0，v9.7.0 实例级重构）：
// /platforms CRUD + 连接测试，替代「改 env 才能换凭证」的运维盲区。
//
// 安全纪律（三件套，缺一即破）：
//   - 凭据写入面：Token/WriteToken/Secret 只进不出——列表/详情回 has_* 布尔，
//     绝不回显明文（含错误体；logredact.Redact 脱敏后上日志）。
//   - 授权面：canManage（会话 admin 或部署超管静态 token）——与 /auth/invites
//     同门，maintainer 不可及（平台凭证 = 实例主权）。
//   - 生效面：写后即热更新（cfg.SetPlatform + SDKCtx.UpsertProvider）——
//     webhook/API/poller/clone 下一请求即走新凭证，免重启。
//
// v9.7.0 语义：
//   - 账户是**实例级**（canonical 行 tenant_id='default'），所有租户共享；
//   - 覆盖是**字段级继承** env（空串继承；ConditionalRequests/WebhookEvents/
//     GitHub App 三件套恒继承），不再整行替换；
//   - 删除覆盖 = 回退 env（有则恢复并重建 provider，无则摘除）；
//   - 列表是合并视图：DB 账户（source=account）+ 仅 env 装配（source=env）；
//   - 运行时装配失败不再静默：响应带 runtime_applied=false + warning。

package service

import (
	"context"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/oagentkit/guardx/logredact"

	"github.com/yi-nology/argus/internal/config"
	"github.com/yi-nology/argus/internal/storage"
)

// platformKeyValid 平台键词表判据：SupportedPlatforms（requirePlatform 同单源）。
func platformKeyValid(key string) bool {
	key = strings.ToLower(key)
	for _, p := range config.SupportedPlatforms {
		if p == key {
			return true
		}
	}
	return false
}

// PlatformAccountInput 平台账户写入面（凭据字段 write-only：空=保持原值）。
type PlatformAccountInput struct {
	Key        string `json:"key"`
	Name       string `json:"name"`
	BaseURL    string `json:"base_url"`
	Token      string `json:"token"`
	WriteToken string `json:"write_token"`
	Secret     string `json:"secret"`
	TokenStyle string `json:"token_style"`
	SkipTLS    bool   `json:"skip_tls"`
	IsDefault  bool   `json:"is_default"`
}

var tokenStyleValid = regexp.MustCompile(`^(|bearer|private)$`)

// CreatePlatformAccount POST /platforms：新建实例账户并热生效。
func (s *Service) CreatePlatformAccount(ctx context.Context, in PlatformAccountInput) (map[string]any, int) {
	return platformAccountCreate(s, ctx, in)
}

// platformAccountCreate 的包级实现（转发壳见原文件）。
func platformAccountCreate(s *Service, ctx context.Context, in PlatformAccountInput) (map[string]any, int) {
	if !canManageInstance(ctx) {
		return map[string]any{"error": "仅实例管理员（default 租户 admin）可管理平台账户"}, http.StatusForbidden
	}
	if s.Store == nil {
		return nil, http.StatusServiceUnavailable
	}
	in.Key = strings.ToLower(strings.TrimSpace(in.Key))
	in.Name = strings.TrimSpace(in.Name)
	if !platformKeyValid(in.Key) {
		return map[string]any{"error": "key 须为已支持平台：" + strings.Join(config.SupportedPlatforms, "/")}, http.StatusBadRequest
	}
	if in.Name == "" {
		return map[string]any{"error": "name 必填"}, http.StatusBadRequest
	}
	// v9.7.0：env 已有凭证时 token 可留空（纯字段覆盖/继承场景）；否则必填。
	if in.Token == "" && !envHasCredentials(s.Cfg, in.Key) {
		return map[string]any{"error": "token 必填（env 未装配该平台凭证时，新建账户必须提供访问令牌）"}, http.StatusBadRequest
	}
	if !tokenStyleValid.MatchString(in.TokenStyle) {
		return map[string]any{"error": "token_style 须为空/bearer/private"}, http.StatusBadRequest
	}
	if existing, _ := s.Store.GetPlatformAccount(ctx, in.Key); existing != nil {
		return map[string]any{"error": "平台账户已存在：" + in.Key}, http.StatusConflict
	}
	row := &storage.PlatformAccount{
		Key: in.Key, Name: in.Name, Type: in.Key, BaseURL: strings.TrimSpace(in.BaseURL),
		Token: in.Token, WriteToken: in.WriteToken, Secret: in.Secret,
		TokenStyle: in.TokenStyle, SkipTLS: in.SkipTLS, IsDefault: in.IsDefault,
		UpdatedBy: TokenFPFromContext(ctx), UpdatedAt: time.Now(),
	}
	if err := s.Store.UpsertPlatformAccount(ctx, row); err != nil {
		s.log().Warn("argus.platforms.create_failed", "key", in.Key, "error", err.Error())
		return map[string]any{"error": "平台账户写入失败"}, http.StatusInternalServerError
	}
	warning := applyPlatformRuntime(s, row)
	s.audit(ctx, "platform.create", "platform", in.Key)
	eff, _ := s.Cfg.Platform(in.Key)
	resp := map[string]any{
		"platform":        platformAccountView(row, eff, envHasCredentials(s.Cfg, in.Key)),
		"runtime_applied": warning == "",
	}
	if warning != "" {
		resp["warning"] = warning
	}
	// 新平台默认关（基线快照）：建完账户不等于租户可用——如实提示去矩阵页启用。
	if baseline, captured, berr := s.Store.GetPlatformBaseline(ctx); berr == nil && captured && !baseline[in.Key] {
		resp["notice"] = "新平台默认对租户关闭：请到「租户平台」页为租户启用"
	}
	return resp, http.StatusOK
}

// UpdatePlatformAccount PUT /platforms/:key：更新账户（凭据留空=保持原值）。
func (s *Service) UpdatePlatformAccount(ctx context.Context, key string, in PlatformAccountInput) (map[string]any, int) {
	return platformAccountUpdate(s, ctx, key, in)
}

// platformAccountUpdate 的包级实现（转发壳见原文件）。
func platformAccountUpdate(s *Service, ctx context.Context, key string, in PlatformAccountInput) (map[string]any, int) {
	if !canManageInstance(ctx) {
		return map[string]any{"error": "仅实例管理员（default 租户 admin）可管理平台账户"}, http.StatusForbidden
	}
	if s.Store == nil {
		return nil, http.StatusServiceUnavailable
	}
	key = strings.ToLower(strings.TrimSpace(key))
	cur, err := s.Store.GetPlatformAccount(ctx, key)
	if err != nil {
		return map[string]any{"error": "平台账户读取失败"}, http.StatusInternalServerError
	}
	if cur == nil {
		return map[string]any{"error": "平台账户不存在：" + key}, http.StatusNotFound
	}
	if in.Name == "" {
		return map[string]any{"error": "name 必填"}, http.StatusBadRequest
	}
	if !tokenStyleValid.MatchString(in.TokenStyle) {
		return map[string]any{"error": "token_style 须为空/bearer/private"}, http.StatusBadRequest
	}
	row := &storage.PlatformAccount{
		Key: key, Name: strings.TrimSpace(in.Name), Type: key,
		BaseURL: strings.TrimSpace(in.BaseURL),
		Token:   in.Token, WriteToken: in.WriteToken, Secret: in.Secret, // 空=保持原值（存储侧兑现）
		TokenStyle: in.TokenStyle, SkipTLS: in.SkipTLS, IsDefault: in.IsDefault,
		UpdatedBy: TokenFPFromContext(ctx), UpdatedAt: time.Now(),
	}
	if err := s.Store.UpsertPlatformAccount(ctx, row); err != nil {
		s.log().Warn("argus.platforms.update_failed", "key", key, "error", err.Error())
		return map[string]any{"error": "平台账户写入失败"}, http.StatusInternalServerError
	}
	// 重读取合并后的实值（凭据「留空不变」后的生效态）。
	merged, _ := s.Store.GetPlatformAccount(ctx, key)
	if merged == nil {
		merged = row
	}
	warning := applyPlatformRuntime(s, merged)
	s.audit(ctx, "platform.update", "platform", key)
	eff, _ := s.Cfg.Platform(key)
	resp := map[string]any{
		"platform":        platformAccountView(merged, eff, envHasCredentials(s.Cfg, key)),
		"runtime_applied": warning == "",
	}
	if warning != "" {
		resp["warning"] = warning
	}
	return resp, http.StatusOK
}

// DeletePlatformAccount DELETE /platforms/:key：删除账户并回退 env（无 env 才摘除）。
func (s *Service) DeletePlatformAccount(ctx context.Context, key string) (map[string]any, int) {
	return platformAccountDelete(s, ctx, key)
}

// platformAccountDelete 的包级实现（转发壳见原文件）。
func platformAccountDelete(s *Service, ctx context.Context, key string) (map[string]any, int) {
	if !canManageInstance(ctx) {
		return map[string]any{"error": "仅实例管理员（default 租户 admin）可管理平台账户"}, http.StatusForbidden
	}
	if s.Store == nil {
		return nil, http.StatusServiceUnavailable
	}
	key = strings.ToLower(strings.TrimSpace(key))
	deleted, err := s.Store.DeletePlatformAccount(ctx, key)
	if err != nil {
		s.log().Warn("argus.platforms.delete_failed", "key", key, "error", err.Error())
		return map[string]any{"error": "平台账户删除失败"}, http.StatusInternalServerError
	}
	// v9.7.0：删除覆盖 = 回退 env（有则恢复并重建 provider；无则摘除）。
	restored, hasEnv := config.RestoreEnvPlatform(s.Cfg, key)
	runtimeApplied := true
	hint := "已摘除该平台（env 无同名装配）"
	if hasEnv {
		hint = "已删除账户覆盖，回退 env 装配"
		if s.SDK != nil {
			if restored.Token != "" || restored.GitHubAppEnabled() {
				if uerr := s.SDK.UpsertProvider(key, restored); uerr != nil {
					msg := logredact.Redact(uerr.Error())
					runtimeApplied = false
					s.log().Warn("argus.platforms.restore_failed", "key", key, "error", msg)
					hint = "已删除账户覆盖；env 回退运行时装配失败：" + msg
				}
			} else {
				s.SDK.RemoveProvider(key)
			}
		}
	} else if s.SDK != nil {
		s.SDK.RemoveProvider(key)
	}
	s.audit(ctx, "platform.delete", "platform", key)
	return map[string]any{
		"deleted": deleted, "restored_env": hasEnv,
		"runtime_applied": runtimeApplied, "hint": hint,
	}, http.StatusOK
}

// TestPlatformAccount POST /platforms/:key/test：连通性 + 能力面实测
// （git-ferry TestConnection 同语义）；结果回填行内留痕（env-only 无行则跳过）。
func (s *Service) TestPlatformAccount(ctx context.Context, key string) (map[string]any, int) {
	return platformAccountTest(s, ctx, key)
}

// platformAccountTest 的包级实现（转发壳见原文件）。
func platformAccountTest(s *Service, ctx context.Context, key string) (map[string]any, int) {
	if !canManageInstance(ctx) {
		return map[string]any{"error": "仅实例管理员（default 租户 admin）可管理平台账户"}, http.StatusForbidden
	}
	key = strings.ToLower(strings.TrimSpace(key))
	if s.SDK == nil {
		return map[string]any{"error": "SDK 未装配"}, http.StatusServiceUnavailable
	}
	p, err := s.SDK.Provider(key)
	if err != nil {
		res := map[string]any{"connected": false, "message": "平台未装配：" + err.Error()}
		recordPlatformTest(s, ctx, key, false, res["message"].(string))
		return res, http.StatusOK
	}
	out, err := p.TestConnection(ctx)
	if err != nil {
		msg := logredact.Redact(err.Error())
		recordPlatformTest(s, ctx, key, false, msg)
		return map[string]any{"connected": false, "message": msg}, http.StatusOK
	}
	result := map[string]any{
		"connected": out.Connected, "message": out.Message,
		"user_name": out.UserName, "can_list_repos": out.CanListRepos,
		"can_read_cr": out.CanReadCR, "can_write_cr": out.CanWriteCR, "can_webhook": out.CanWebhook,
	}
	msg := out.Message
	if out.Connected {
		msg = "ok"
	}
	recordPlatformTest(s, ctx, key, out.Connected, msg)
	return result, http.StatusOK
}

// applyPlatformRuntime 账户行 → 运行时生效（env 字段级合并 + cfg 覆盖 + SDK 重建）。
// 失败不回滚 DB（配置已落库，重启/下次写自动重试生效）；返回脱敏 warning
// 供响应透出——v9.7.0 起不再静默成功。
func applyPlatformRuntime(s *Service, row *storage.PlatformAccount) string {
	env, _ := config.EnvPlatform(s.Cfg, row.Key)
	override := config.PlatformConfig{
		BaseURL:    row.BaseURL,
		Token:      row.Token,
		WriteToken: row.WriteToken,
		Secret:     row.Secret,
		TokenStyle: row.TokenStyle,
		SkipTLS:    row.SkipTLS,
	}
	pc := config.MergePlatformConfig(env, override, true)
	s.Cfg.SetPlatform(row.Key, pc)
	if s.SDK != nil {
		if err := s.SDK.UpsertProvider(row.Key, pc); err != nil {
			msg := logredact.Redact(err.Error())
			s.log().Warn("argus.platforms.runtime_apply_failed", "key", row.Key, "error", msg)
			return "账户已保存，但运行时装配失败：" + msg
		}
	}
	return ""
}

// recordPlatformTest 测试结果回填（best-effort，失败只告警）。
func recordPlatformTest(s *Service, ctx context.Context, key string, ok bool, msg string) {
	if s.Store == nil {
		return
	}
	result := "ok"
	if !ok {
		result = "err:" + msg
	}
	if len(result) > 255 {
		result = result[:255]
	}
	if err := s.Store.UpdatePlatformAccountTest(ctx, key, result); err != nil {
		s.log().Warn("argus.platforms.test_record_failed", "key", key, "error", err.Error())
	}
}
