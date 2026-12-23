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
