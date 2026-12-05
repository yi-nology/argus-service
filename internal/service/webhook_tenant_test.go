// webhook_tenant_test.go —— webhook 入站租户闸/白名单门/限速（#82）。

package service

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/yi-nology/argus/internal/config"
	"github.com/yi-nology/argus/internal/storage"
	"github.com/yi-nology/argus/internal/tenant"
)

// newWebhookTestService 内存 SQLite 存储 + 最小 Service（webhook 闸三测共用）。
// Store 为 nil 的形态留给纯判定测试（RepoAllowed）；需要存储的用本 helper。
func newWebhookTestService(t *testing.T) (*Service, context.Context) {
	t.Helper()
	st, err := storage.Open("file:" + filepath.Join(t.TempDir(), "wh.db"))
	if err != nil {
		t.Fatalf("Open 失败: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return &Service{Cfg: &config.Config{}, Store: st, Log: testLogger{}}, context.Background()
}

// storageTenantRepo 造映射行（免测试文件展开 storage 包类型细节）。
func storageTenantRepo(platform, owner, repo, tid string) storage.TenantRepo {
	return storage.TenantRepo{TenantID: tid, Platform: platform, Owner: owner, Repo: repo}
}

// TestWebhookTenantOf_MappedAndDefault 坐标映射反查：登记 → 租户；未登记 →
// default（存量部署隐式归属，零行为变化）。
func TestWebhookTenantOf_MappedAndDefault(t *testing.T) {
	s, ctx := newWebhookTestService(t)
	ctxA := tenant.NewContext(ctx, "tenant-a")
	if err := s.Store.UpsertTenantRepo(ctxA, storageTenantRepo("gitea", "acme", "web", "tenant-a")); err != nil {
		t.Fatal(err)
	}
	if got := s.webhookTenantOf(ctx, "gitea", "acme", "web"); got != "tenant-a" {
		t.Fatalf("登记坐标应归 tenant-a, got %q", got)
	}
	if got := s.webhookTenantOf(ctx, "gitea", "other", "repo"); got != tenant.Default {
		t.Fatalf("未登记坐标应归 default, got %q", got)
	}
	// 映射不串租户：default 上下文也反查得到同一映射（路由表跨租户可见）。
	if got := s.webhookTenantOf(context.Background(), "gitea", "acme", "web"); got != "tenant-a" {
		t.Fatalf("路由表应跨 ctx 可见, got %q", got)
	}
}

// TestWebhookRepoAllowed 全局白名单门（#82：清单外坐标拒绝建任务）。
func TestWebhookRepoAllowed(t *testing.T) {
	s, _ := newWebhookTestService(t)
	s.Cfg.RepoAllowlist = []string{"gitlab:obs/*", "gitea:acme/web"}
	cases := map[string]bool{
		"gitea:acme/web":   true,
		"gitlab:obs/api":   true,
		"gitea:acme/other": false,
		"github:acme/web":  false,
	}
	for repo, want := range cases {
		if got := s.webhookRepoAllowed(repo); got != want {
			t.Errorf("webhookRepoAllowed(%q) = %v, want %v", repo, got, want)
		}
	}
	// 空白名单：判定器本身恒 false，放行语义在调用门（len>0 才查）——
	// 兼容形态由 admission 的 len(RepoAllowlist)>0 前置条件承担。
	s.Cfg.RepoAllowlist = nil
	if s.webhookRepoAllowed("gitea:any/thing") {
		t.Error("空清单下判定器应恒 false（放行语义在调用门 len>0 前置）")
	}
}

// TestWebhookRateOK per-repo 限速闸：限速开启时同 key 连打超限、异 key 不互压。
func TestWebhookRateOK(t *testing.T) {
	s, _ := newWebhookTestService(t)
	s.Cfg.WebhookRateRPM = 600 // burst = max(10, 100) —— 单测窗口内可控
	if !s.webhookRateOK("gitea:a/b") {
		t.Fatal("首请求应放行")
	}
	// 同 key 灌满 burst（100）。
	for i := 0; i < 99; i++ {
		s.webhookRateOK("gitea:a/b")
	}
	if s.webhookRateOK("gitea:a/b") {
		t.Fatal("同 key 超 burst 应限流")
	}
	if !s.webhookRateOK("gitea:c/d") {
		t.Fatal("异 key 不应互压（per-repo 桶）")
	}
	// 0 = 关闭。
	s2, _ := newWebhookTestService(t)
	s2.Cfg.WebhookRateRPM = 0
	if !s2.webhookRateOK("gitea:a/b") {
		t.Fatal("限速关闭应恒放行")
	}
}

// TestWebhookSecretCandidates 签名密钥候选集（#82）：全局打头+租户密钥去重追加。
func TestWebhookSecretCandidates(t *testing.T) {
	s, _ := newWebhookTestService(t)
	s.Cfg.TenantProfiles = map[string]config.TenantProfile{
		"tenant-a": {Platforms: map[string]config.PlatformConfig{
			"gitea":  {Secret: "sec-a"},
			"github": {Secret: "sec-gh"},
		}},
		"tenant-b": {Platforms: map[string]config.PlatformConfig{
			"gitea": {Secret: "sec-b"},
		}},
		"tenant-c": {Platforms: map[string]config.PlatformConfig{
			"gitea": {Secret: "sec-a"}, // 与 tenant-a 重复——去重
		}},
	}
	cands := s.webhookSecretCandidates("gitea", "global-sec")
	if len(cands) != 3 || cands[0].secret != "global-sec" || cands[0].tenants != nil {
		t.Fatalf("候选集应 [global(nil), sec-a, sec-b] 去重, got %+v", cands)
	}
	bySecret := map[string]map[string]bool{}
	for _, c := range cands[1:] {
		bySecret[c.secret] = c.tenants
	}
	if !bySecret["sec-a"]["tenant-a"] || !bySecret["sec-a"]["tenant-c"] || len(bySecret["sec-a"]) != 2 {
		t.Fatalf("sec-a 应合并归属 {tenant-a,tenant-c}: %+v", bySecret["sec-a"])
	}
	if !bySecret["sec-b"]["tenant-b"] || len(bySecret["sec-b"]) != 1 {
		t.Fatalf("sec-b 应归属 tenant-b: %+v", bySecret["sec-b"])
	}
	// 平台维度隔离：github 只带全局+sec-gh。
	gh := s.webhookSecretCandidates("github", "global-sec")
	if len(gh) != 2 || gh[1].secret != "sec-gh" || !gh[1].tenants["tenant-a"] {
		t.Fatalf("github 候选集错: %+v", gh)
	}
}

// TestWebhookSecretTenantBinding 验签密钥归属校验（2026-12-05 审计）：
// 租户 secret 只能签自己租户的仓库事件；全局 secret 保持实例级跨租户能力。
func TestWebhookSecretTenantBinding(t *testing.T) {
	global := &webhookSecretCandidate{secret: "g"}
	scoped := &webhookSecretCandidate{secret: "a", tenants: map[string]bool{"tenant-a": true, "tenant-c": true}}
	cases := []struct {
		name     string
		c        *webhookSecretCandidate
		resolved string
		want     bool
	}{
		{"全局密钥任意租户", global, "tenant-b", true},
		{"租户密钥命中自身", scoped, "tenant-a", true},
		{"租户密钥命中复用租户", scoped, "tenant-c", true},
		{"租户密钥签他租户事件", scoped, "tenant-b", false},
		{"无候选保守放行", nil, "tenant-b", true},
	}
	for _, tc := range cases {
		if got := webhookSecretAllowsTenant(tc.c, tc.resolved); got != tc.want {
			t.Errorf("%s: got=%v want=%v", tc.name, got, tc.want)
		}
	}
}

// TestCORSAllowedOrigin Origin 白名单判定（#104）：空清单=不校验；命中/未命中。
func TestCORSAllowedOrigin(t *testing.T) {
	s, _ := newWebhookTestService(t)
	// 空清单兼容形态：一切放行。
	if !s.corsAllowedOrigin("https://evil.example") {
		t.Fatal("空清单应不校验")
	}
	s.Cfg.CORSAllowOrigins = []string{"https://review.example", "https://wiki.example"}
	if !s.corsAllowedOrigin("") {
		t.Fatal("无 Origin 头（非浏览器）应放行")
	}
	if !s.corsAllowedOrigin("https://review.example") {
		t.Fatal("清单内应放行")
	}
	if s.corsAllowedOrigin("https://evil.example") {
		t.Fatal("清单外应拒绝")
	}
}
