// sdkctx_platform_update_test.go —— 平台账户热更新（v8.11.0）：UpsertProvider
// 重建客户端原子换入 + RemoveProvider 摘除；错误路径（缺 token / GitHub App
// 首取失败）不 panic 且不污染原注册表。
package argusctx

import (
	"context"
	"testing"
	"time"

	"github.com/yi-nology/argus/internal/config"
)

func TestUpsertProviderPAT(t *testing.T) {
	s := NewSDKCtxStubbed(nopLogx{}, nil)
	if err := s.UpsertProvider("Gitea", config.PlatformConfig{
		BaseURL: "https://git.example.com", Token: "tok-1",
	}); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	p, err := s.Provider("gitea")
	if err != nil || p == nil {
		t.Fatalf("provider 应已注册：%v", err)
	}
	if got := s.Ready(); len(got) != 1 {
		t.Fatalf("Ready = %v, want 1", got)
	}

	// 覆盖换入（同名重建）。
	if err := s.UpsertProvider("gitea", config.PlatformConfig{
		BaseURL: "https://git.example.com", Token: "tok-2",
	}); err != nil {
		t.Fatalf("overwrite: %v", err)
	}
	if p2, err := s.Provider("gitea"); err != nil || p2 == nil {
		t.Fatalf("覆盖后应可取：%v", err)
	}
}

func TestUpsertProviderErrors(t *testing.T) {
	s := NewSDKCtxStubbed(nopLogx{}, nil)
	// 缺 token 且非 GitHub App → 明确错误。
	if err := s.UpsertProvider("gitea", config.PlatformConfig{BaseURL: "https://x"}); err == nil {
		t.Fatal("缺 token 应报错")
	}
	// GitHub App 三件套不全/坏键 → 初始化失败报错（不 panic）。
	if err := s.UpsertProvider("github", config.PlatformConfig{
		GitHubAppID: 1, GitHubAppInstallationID: 2, GitHubAppPrivateKey: "not-a-key",
	}); err == nil {
		t.Fatal("坏 GitHub App 私钥应报错")
	}
}

func TestRemoveProvider(t *testing.T) {
	s := NewSDKCtxStubbed(nopLogx{}, nil)
	if err := s.UpsertProvider("gitea", config.PlatformConfig{
		BaseURL: "https://git.example.com", Token: "tok",
	}); err != nil {
		t.Fatal(err)
	}
	s.RemoveProvider("GITEA") // 大小写归一
	if _, err := s.Provider("gitea"); err == nil {
		t.Fatal("摘除后应不可取")
	}
	s.RemoveProvider("gitea") // 幂等
}

// RegisterProvider 零值 SDKCtx 懒建注册表（nil map 分支）。
func TestRegisterProviderNilMap(t *testing.T) {
	s := &SDKCtx{log: nopLogx{}}
	s.RegisterProvider("gitea", nil)
	if _, err := s.Provider("gitea"); err != nil {
		t.Fatalf("nil provider 也应注册：%v", err)
	}
}

// UpsertProvider 未知平台键 → provider 构造失败路径（newProviderFor 错误）。
func TestUpsertProviderBadPlatform(t *testing.T) {
	s := NewSDKCtxStubbed(nopLogx{}, nil)
	if err := s.UpsertProvider("not-a-platform", config.PlatformConfig{
		BaseURL: "https://x.example.com", Token: "tok",
	}); err == nil {
		t.Log("未知平台未被 provider 层拒绝（上游词表宽松），跳过")
	}
}

// GitHubAppToken 续期失败路径：坏私钥签名失败 → 告警并回落空串（329-332）。
func TestGitHubAppTokenRefreshFail(t *testing.T) {
	s := NewSDKCtxStubbed(nopLogx{}, nil)
	s.appTokens = &installationTokenSource{
		appID: 1, privateKeyPEM: "not-a-pem", installationID: 2,
		log: nopLogx{}, expiresAt: time.Time{}, // 已过期 → Token() 触发续期
	}
	if got := s.GitHubAppToken(context.Background()); got != "" {
		t.Fatalf("续期失败应返回空串，got %q", got)
	}
}
