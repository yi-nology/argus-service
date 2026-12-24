package config

import (
	"testing"
)

func TestSSOConfigOIDCRequiresIssuer(t *testing.T) {
	base := SSOConfig{Provider: "oidc", ClientID: "c", RedirectURL: "https://rp/cb"}
	if base.Enabled() {
		t.Fatal("oidc 缺 issuer 必须视为未启用")
	}
	withEndpoints := base
	withEndpoints.AuthURL, withEndpoints.TokenURL, withEndpoints.UserInfoURL = "https://op/a", "https://op/t", "https://op/u"
	if withEndpoints.Enabled() {
		t.Fatal("oidc 不得靠显式端点绕过 Discovery")
	}
	withIssuer := base
	withIssuer.IssuerURL = "https://op"
	if !withIssuer.Enabled() {
		t.Fatal("oidc 配齐 issuer 应启用")
	}
}

// TestLoadSSOConfigOIDCClearsExplicitEndpoints oidc provider 的残留显式端点 env
// 在装载期即被清空（#315）：不会把授权/换票导向旧主机。
func TestLoadSSOConfigOIDCClearsExplicitEndpoints(t *testing.T) {
	t.Setenv("ARGUS_SSO_PROVIDER", "OIDC")
	t.Setenv("ARGUS_SSO_ISSUER_URL", "https://idp.example")
	t.Setenv("ARGUS_SSO_CLIENT_ID", "c")
	t.Setenv("ARGUS_SSO_REDIRECT_URL", "https://rp/cb")
	t.Setenv("ARGUS_SSO_AUTH_URL", "https://old.example/authorize")
	t.Setenv("ARGUS_SSO_TOKEN_URL", "https://old.example/token")
	t.Setenv("ARGUS_SSO_USERINFO_URL", "https://old.example/userinfo")

	cfg := loadSSOConfig()
	if !cfg.Enabled() {
		t.Fatal("oidc + issuer 应启用")
	}
	if cfg.AuthURL != "" || cfg.TokenURL != "" || cfg.UserInfoURL != "" {
		t.Fatalf("oidc provider 必须忽略残留显式端点: auth=%q token=%q userinfo=%q",
			cfg.AuthURL, cfg.TokenURL, cfg.UserInfoURL)
	}
	// 非 oidc provider 仍可使用显式端点。
	t.Setenv("ARGUS_SSO_PROVIDER", "gitlab")
	t.Setenv("ARGUS_SSO_AUTH_URL", "https://git.corp.local/oauth/authorize")
	if got := loadSSOConfig(); got.AuthURL != "https://git.corp.local/oauth/authorize" {
		t.Fatalf("gitlab 显式端点不应被清空: %q", got.AuthURL)
	}
}

func TestConfigValidateRejectsInvalidEnums(t *testing.T) {
	bad := []struct {
		name string
		cfg  Config
	}{
		{"非法 ReportMode", Config{ReportMode: "turbo"}},
		{"非法 ReportTemplate", Config{ReportTemplate: "custom"}},
		{"非法 FixPushMode", Config{FixPushMode: "auto"}},
		{"非法 CommentGate", Config{CommentGate: "public"}},
		{"SSO 默认授 admin", Config{SSO: SSOConfig{DefaultRole: "admin"}}},
	}
	for _, tc := range bad {
		if err := tc.cfg.Validate(); err == nil {
			t.Errorf("%s 应校验失败", tc.name)
		}
	}
	okCfg := Config{
		ReportMode:     "both",
		ReportTemplate: "standard",
		FixPushMode:    "confirm",
		CommentGate:    "collaborator",
		SSO:            SSOConfig{DefaultRole: "operator"},
	}
	if err := okCfg.Validate(); err != nil {
		t.Fatalf("合法配置不应失败: %v", err)
	}
}
