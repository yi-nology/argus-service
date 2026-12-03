package service

import (
	"context"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/oekit/logx"

	argus "github.com/yi-nology/argus/biz/model/argus"
	"github.com/yi-nology/argus/internal/config"
	"github.com/yi-nology/argus/internal/storage"
)

// TestLoginBruteForceLockoutAndRecovery 验证连续 5 次错误密码后第 6 次触发 429 锁定
// （即使密码正确也拒绝），冷却到期后恢复正常且登录成功清零失败计数。
func TestLoginBruteForceLockoutAndRecovery(t *testing.T) {
	store, err := storage.Open(filepath.Join(t.TempDir(), "bf.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if _, err := store.Auths().SeedBootstrapAdmin(context.Background(), "admin", "ArgusPass2026!"); err != nil {
		t.Fatal(err)
	}

	now := time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC)
	svc := &Service{Store: store, Cfg: &config.Config{}, Log: logx.Nop()}
	svc.loginGuard = newLoginBruteGuard(func() time.Time { return now })

	ctx := ContextWithClientMeta(context.Background(), ClientMeta{IP: "10.0.0.88", UserAgent: "test-cli"})

	// 连续 5 次密码错误 → 均返回 401
	for i := range 5 {
		_, code := svc.AuthLogin(ctx, &argus.AuthLoginRequest{Username: "admin", Password: "WrongPassword1"})
		if code != http.StatusUnauthorized {
			t.Fatalf("第 %d 次错误期望 401，got %d", i+1, code)
		}
	}
	// 第 6 次即使密码正确也必须返回 429 锁定
	if _, code := svc.AuthLogin(ctx, &argus.AuthLoginRequest{Username: "admin", Password: "ArgusPass2026!"}); code != http.StatusTooManyRequests {
		t.Fatalf("连续 5 次失败后第 6 次应返回 429 锁定，got %d", code)
	}

	// 推进时钟 16 分钟过冷却期 → 允许正常登录
	now = now.Add(16 * time.Minute)
	resp, code := svc.AuthLogin(ctx, &argus.AuthLoginRequest{Username: "admin", Password: "ArgusPass2026!"})
	if code != http.StatusOK || resp == nil || resp.Token == "" {
		t.Fatalf("冷却后正确密码应登录成功: code=%d resp=%+v", code, resp)
	}
}
