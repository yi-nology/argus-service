// tenant_bot_username_test.go —— #312 装配面租户 bot 身份解析器回归。

package bootstrap

import (
	"context"
	"testing"

	"github.com/yi-nology/argus/internal/config"
	"github.com/yi-nology/argus/internal/tenant"
)

func TestTenantBotUsernameResolver(t *testing.T) {
	cfg := &config.Config{
		BotUsername: "argus-bot",
		TenantProfiles: map[string]config.TenantProfile{
			"tenant-a": {BotUsername: "bot-a"},
			"tenant-c": {LLM: config.TenantLLM{Model: "m"}},
		},
	}
	resolve := tenantBotUsername(cfg)
	if got := resolve(tenant.NewContext(context.Background(), "tenant-a")); got != "bot-a" {
		t.Fatalf("tenant-a 应解析为 bot-a，got %q", got)
	}
	if got := resolve(context.Background()); got != "argus-bot" {
		t.Fatalf("无租户应回落全局 argus-bot，got %q", got)
	}
	if got := resolve(tenant.NewContext(context.Background(), "tenant-c")); got != "argus-bot" {
		t.Fatalf("profile 未配 bot_username 应回落全局，got %q", got)
	}
	if got := tenantBotUsername(nil)(context.Background()); got != "" {
		t.Fatalf("nil cfg 应返回空串，got %q", got)
	}
}
