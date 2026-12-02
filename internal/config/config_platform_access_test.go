// config_platform_access_test.go —— 平台访问器契约（v8.11.0）：
// 读写走锁 + 拷贝替换；并发读写不撕裂（race 门下跑）。
package config

import (
	"sync"
	"testing"
)

func TestPlatformAccessors(t *testing.T) {
	c := &Config{Platforms: map[string]PlatformConfig{}}

	c.SetPlatform("gitea", PlatformConfig{Token: "a", SkipTLS: true})
	pc, ok := c.Platform("gitea")
	if !ok || pc.Token != "a" || !c.PlatformSkipTLS("gitea") {
		t.Fatalf("set/get: %+v ok=%v", pc, ok)
	}

	c.SetPlatform("gitlab", PlatformConfig{Token: "b"})
	if len(c.PlatformKeys()) != 2 || len(c.PlatformSnapshot()) != 2 {
		t.Fatal("keys/snapshot 数不对")
	}

	// 覆盖写。
	c.SetPlatform("gitea", PlatformConfig{Token: "a2"})
	if pc, _ := c.Platform("gitea"); pc.Token != "a2" {
		t.Fatal("覆盖写失败")
	}

	if !c.DeletePlatform("gitea") || c.DeletePlatform("gitea") {
		t.Fatal("delete 幂等语义错")
	}
	if _, ok := c.Platform("gitea"); ok {
		t.Fatal("删除后仍可读")
	}
}

func TestPlatformAccessorsConcurrent(t *testing.T) {
	c := &Config{Platforms: map[string]PlatformConfig{"gitea": {Token: "seed"}}}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(2)
		go func(i int) {
			defer wg.Done()
			c.SetPlatform("p", PlatformConfig{Token: "x"})
		}(i)
		go func() {
			defer wg.Done()
			_, _ = c.Platform("gitea")
			_ = c.PlatformKeys()
			_ = c.PlatformSnapshot()
		}()
	}
	wg.Wait()
}

// TestMergePlatformConfigFieldLevel v9.7.0：账户覆盖是字段级继承，不再整行
// 替换——空串继承 env、三件套恒继承；SkipTLS 由调用方显式表态。
func TestMergePlatformConfigFieldLevel(t *testing.T) {
	base := PlatformConfig{
		BaseURL: "https://env.example", Token: "env-token", WriteToken: "env-write",
		Secret: "env-secret", TokenStyle: "private", SkipTLS: true,
		ConditionalRequests: true, WebhookEvents: "push,mr",
		GitHubAppID: 7, GitHubAppPrivateKey: "pem", GitHubAppInstallationID: 8,
	}
	// 账户只覆盖 token 与 token_style，其余留空 = 继承 env。
	got := MergePlatformConfig(base, PlatformConfig{Token: "acct-token", TokenStyle: "bearer"}, true)
	if got.BaseURL != base.BaseURL || got.WriteToken != base.WriteToken || got.Secret != base.Secret {
		t.Fatalf("空字段未继承 env：%+v", got)
	}
	if got.Token != "acct-token" || got.TokenStyle != "bearer" {
		t.Fatalf("非空字段未覆盖：%+v", got)
	}
	if !got.ConditionalRequests || got.WebhookEvents != "push,mr" ||
		got.GitHubAppID != 7 || got.GitHubAppPrivateKey != "pem" || got.GitHubAppInstallationID != 8 {
		t.Fatalf("三件套未继承 env：%+v", got)
	}
	// 账户行存在：SkipTLS 用账户值（false 可显式关掉 env 的 true）。
	if got.SkipTLS {
		t.Fatal("overrideSkipTLS=true 时应用账户值")
	}
	// 无账户行：SkipTLS 继承 env。
	if !MergePlatformConfig(base, PlatformConfig{}, false).SkipTLS {
		t.Fatal("overrideSkipTLS=false 时应继承 env SkipTLS")
	}
}

// TestEnvSnapshotRestore v9.7.0：env 快照不可变；删账户覆盖回退 env。
func TestEnvSnapshotRestore(t *testing.T) {
	c := &Config{Platforms: map[string]PlatformConfig{
		"gitlab": {BaseURL: "https://gitlab.env", Token: "env", ConditionalRequests: true},
	}}
	snapshotEnvPlatforms(c)
	// 账户覆盖（模拟运行期合并写）。
	c.SetPlatform("gitlab", PlatformConfig{BaseURL: "https://acct", Token: "acct"})
	if env, ok := EnvPlatform(c, "gitlab"); !ok || env.Token != "env" || !env.ConditionalRequests {
		t.Fatalf("env 快照被污染：%+v ok=%v", env, ok)
	}
	pc, ok := RestoreEnvPlatform(c, "gitlab")
	if !ok || pc.Token != "env" || pc.BaseURL != "https://gitlab.env" {
		t.Fatalf("回退 env 失败：%+v ok=%v", pc, ok)
	}
	if now, _ := c.Platform("gitlab"); now.Token != "env" {
		t.Fatalf("回退后 cfg 不是 env 值：%+v", now)
	}
	// 无 env 的平台：回退 = 摘除。
	c.SetPlatform("gitea", PlatformConfig{Token: "acct"})
	if _, ok := RestoreEnvPlatform(c, "gitea"); ok {
		t.Fatal("无 env 平台回退应返回 false")
	}
	if _, ok := c.Platform("gitea"); ok {
		t.Fatal("无 env 平台回退后应摘除")
	}
}
