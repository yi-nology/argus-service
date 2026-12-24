package service

import (
	"context"
	"testing"

	"github.com/yi-nology/argus/internal/config"
)

// TestCapabilities_RepoAllowlistRedaction 完整 repo_allowlist 仅 admin 档返回；
// 任意 read/ci token（或未鉴权 ctx）只能看到 repo_allowlist_configured 布尔（#327）。
func TestCapabilities_RepoAllowlistRedaction(t *testing.T) {
	list := []string{"gitlab:tenant-a/secret", "github:other/repo"}
	s := &Service{Cfg: &config.Config{RepoAllowlist: list}}

	for _, scope := range []string{"", "read", "ci"} {
		caps := s.Capabilities(ContextWithScope(context.Background(), scope))
		if got := caps["repo_allowlist_configured"]; got != true {
			t.Errorf("scope=%q repo_allowlist_configured = %v, want true", scope, got)
		}
		if _, ok := caps["repo_allowlist"]; ok {
			t.Errorf("scope=%q 不得返回完整 repo_allowlist: %v", scope, caps["repo_allowlist"])
		}
	}

	adminCaps := s.Capabilities(ContextWithScope(context.Background(), "admin"))
	if got := adminCaps["repo_allowlist"]; got != "gitlab:tenant-a/secret,github:other/repo" {
		t.Errorf("admin repo_allowlist = %v", got)
	}

	empty := (&Service{Cfg: &config.Config{}}).Capabilities(ContextWithScope(context.Background(), "read"))
	if got := empty["repo_allowlist_configured"]; got != false {
		t.Errorf("未配置白名单 repo_allowlist_configured = %v, want false", got)
	}
	if _, ok := empty["repo_allowlist"]; ok {
		t.Errorf("非 admin 不得返回 repo_allowlist（即使为空）")
	}
	emptyAdmin := (&Service{Cfg: &config.Config{}}).Capabilities(ContextWithScope(context.Background(), "admin"))
	if got := emptyAdmin["repo_allowlist"]; got != "all" {
		t.Errorf("admin 未配置白名单 repo_allowlist = %v, want all", got)
	}
}

// TestCapabilities_FixPushMode 修复推送形态暴露（v7.0 阶段 2）：
// fix_push=环开关 bool（契约不变），fix_push_mode=branch|direct|""（新增面）。
func TestCapabilities_FixPushMode(t *testing.T) {
	cases := []struct {
		name     string
		cfg      *config.Config
		wantOn   bool
		wantMode string
	}{
		{"nil cfg", nil, false, ""},
		{"branch", &config.Config{FixPush: true, FixPushMode: "branch"}, true, "branch"},
		{"direct", &config.Config{FixPush: true, FixPushMode: "direct"}, true, "direct"},
		{"off", &config.Config{}, false, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := &Service{Cfg: c.cfg}
			caps := s.Capabilities(context.Background())
			if got := caps["fix_push"]; got != c.wantOn {
				t.Errorf("fix_push = %v, want %v", got, c.wantOn)
			}
			if got := caps["fix_push_mode"]; got != c.wantMode {
				t.Errorf("fix_push_mode = %v, want %q", got, c.wantMode)
			}
		})
	}
}
