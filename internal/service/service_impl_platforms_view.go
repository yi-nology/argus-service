// service_impl_platforms_view.go —— 平台账户读侧：合并视图（DB 账户 +
// 仅 env 装配）与视图构造（v9.7.0 自 service_impl_platforms.go 拆出，
// 400 行阈值纪律）。

package service

import (
	"context"
	"net/http"
	"sort"
	"time"

	"github.com/yi-nology/argus/internal/config"
	"github.com/yi-nology/argus/internal/storage"
)

// PlatformAccountView 平台账户 API 视图（凭据只出布尔/掩码，不出明文）。
type PlatformAccountView struct {
	Key        string `json:"key"`
	Name       string `json:"name"`
	Type       string `json:"type"`
	BaseURL    string `json:"base_url"`
	TokenStyle string `json:"token_style,omitempty"`
	SkipTLS    bool   `json:"skip_tls"`
	IsDefault  bool   `json:"is_default"`
	HasToken   bool   `json:"has_token"`
	// Source account=DB 账户行（可编辑/删除）；env=仅 env 装配（只读可测试，
	// 可「覆盖为账户」）。
	Source string `json:"source"`
	// EnvPresent 同名 env 装配是否存在（账户卡片显示「继承 env」）。
	EnvPresent     bool   `json:"env_present"`
	HasWriteToken  bool   `json:"has_write_token"`
	HasSecret      bool   `json:"has_secret"`
	LastTestAt     string `json:"last_test_at,omitempty"`
	LastTestResult string `json:"last_test_result,omitempty"`
	UpdatedAt      string `json:"updated_at,omitempty"`
}

// envHasCredentials env 装配是否已有可用凭证（token 或 GitHub App）。
func envHasCredentials(cfg *config.Config, key string) bool {
	if cfg == nil {
		return false
	}
	pc, ok := config.EnvPlatform(cfg, key)
	if !ok {
		return false
	}
	return pc.Token != "" || pc.GitHubAppEnabled()
}

// platformAccountView DB 账户行 → 视图（eff = 合并后的有效配置）。
func platformAccountView(row *storage.PlatformAccount, eff config.PlatformConfig, envPresent bool) PlatformAccountView {
	v := PlatformAccountView{
		Key: row.Key, Name: row.Name, Type: row.Type,
		BaseURL: eff.BaseURL, TokenStyle: eff.TokenStyle, SkipTLS: eff.SkipTLS,
		IsDefault: row.IsDefault, Source: "account", EnvPresent: envPresent,
		HasToken: eff.Token != "", HasWriteToken: eff.WriteToken != "", HasSecret: eff.Secret != "",
		LastTestResult: row.LastTestResult,
	}
	if row.LastTestAt != nil {
		v.LastTestAt = row.LastTestAt.UTC().Format(time.RFC3339)
	}
	if !row.UpdatedAt.IsZero() {
		v.UpdatedAt = row.UpdatedAt.UTC().Format(time.RFC3339)
	}
	return v
}

// envPlatformView 仅 env 装配的平台 → 只读视图（无 DB 行）。
func envPlatformView(key string, eff config.PlatformConfig) PlatformAccountView {
	return PlatformAccountView{
		Key: key, Name: key, Type: key,
		BaseURL: eff.BaseURL, TokenStyle: eff.TokenStyle, SkipTLS: eff.SkipTLS,
		Source: "env", EnvPresent: true,
		HasToken: eff.Token != "", HasWriteToken: eff.WriteToken != "", HasSecret: eff.Secret != "",
	}
}

// ListPlatformAccounts GET /platforms：合并视图（DB 账户 + 仅 env 装配）。
func (s *Service) ListPlatformAccounts(ctx context.Context) (map[string]any, int) {
	return platformAccountsList(s, ctx)
}

// platformAccountsList 的包级实现（转发壳见原文件）。
func platformAccountsList(s *Service, ctx context.Context) (map[string]any, int) {
	if !canManageInstance(ctx) {
		return map[string]any{"error": "仅实例管理员（default 租户 admin）可管理平台账户"}, http.StatusForbidden
	}
	if s.Store == nil {
		return nil, http.StatusServiceUnavailable
	}
	rows, err := s.Store.ListPlatformAccounts(ctx)
	if err != nil {
		s.log().Warn("argus.platforms.list_failed", "error", err.Error())
		return map[string]any{"error": "平台账户读取失败"}, http.StatusInternalServerError
	}
	byKey := make(map[string]*storage.PlatformAccount, len(rows))
	for _, r := range rows {
		byKey[r.Key] = r
	}
	views := make([]PlatformAccountView, 0, len(config.SupportedPlatforms))
	seen := make(map[string]bool, len(config.SupportedPlatforms))
	// effFor：优先合并后的 cfg；cfg 缺失（未走 bootstrap 的测试/嵌入形态）
	// 回落 DB 行字段，保证视图不出现"有行无凭证"的假空态。
	effFor := func(key string) (config.PlatformConfig, bool) {
		if pc, ok := s.Cfg.Platform(key); ok {
			return pc, true
		}
		if row := byKey[key]; row != nil {
			return config.PlatformConfig{
				BaseURL: row.BaseURL, Token: row.Token, WriteToken: row.WriteToken,
				Secret: row.Secret, TokenStyle: row.TokenStyle, SkipTLS: row.SkipTLS,
			}, true
		}
		return config.PlatformConfig{}, false
	}
	for _, key := range config.SupportedPlatforms {
		seen[key] = true
		eff, ok := effFor(key)
		envPresent := envHasCredentials(s.Cfg, key)
		if row, ok := byKey[key]; ok {
			views = append(views, platformAccountView(row, eff, envPresent))
			continue
		}
		// 无 DB 行：只展示 env 已装配且有凭证的平台（与 requirePlatform 同判据）。
		if ok && (eff.Token != "" || eff.GitHubAppEnabled()) {
			views = append(views, envPlatformView(key, eff))
		}
	}
	// 非词表历史行（理论上不可写，防御性保留可见性）。
	for _, key := range sortedPlatformKeys(byKey) {
		if seen[key] {
			continue
		}
		eff, _ := effFor(key)
		views = append(views, platformAccountView(byKey[key], eff, envHasCredentials(s.Cfg, key)))
	}
	// is_default 前置，其余按 key 字典序（deployed_platforms 同序语义）。
	sort.SliceStable(views, func(i, j int) bool {
		if views[i].IsDefault != views[j].IsDefault {
			return views[i].IsDefault
		}
		return views[i].Key < views[j].Key
	})
	return map[string]any{"platforms": views, "total": len(views)}, http.StatusOK
}

func sortedPlatformKeys(m map[string]*storage.PlatformAccount) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
