package config

import (
	"testing"
)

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
