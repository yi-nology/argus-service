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

// TestLoginBruteGuardSharedAcrossReplicas #143 防回归：双「副本」（两个守卫实例）
// 共享同一存储时——①失败计数合并（各 3 次即触发锁，不再 ×N 摊薄）；②锁跨副本
// 可见；③锁态持久（新守卫实例=重启后仍在锁定期）；④登录成功清零共享态。
func TestLoginBruteGuardSharedAcrossReplicas(t *testing.T) {
	store, err := storage.Open(filepath.Join(t.TempDir(), "bf-ha.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	now := time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)
	nowFn := func() time.Time { return now }
	auth := store.Auths()
	replicaA := newLoginBruteGuardWithStore(nowFn, auth)
	replicaB := newLoginBruteGuardWithStore(nowFn, auth)
	ctx := context.Background()
	keys := loginGuardKeys("default", "victim", "10.0.0.7")

	// A 打 3 次 + B 打 3 次（旧内存形态各算各的=6 次也未必锁；共享态应第 5 次即锁）
	if replicaA.recordFailure(ctx, keys...) {
		t.Fatal("3 次内不应锁定（A 第 1 次）")
	}
	replicaA.recordFailure(ctx, keys...)
	if replicaA.recordFailure(ctx, keys...) {
		t.Fatal("A 连 3 次不应锁定")
	}
	replicaB.recordFailure(ctx, keys...)
	if !replicaB.recordFailure(ctx, keys...) {
		t.Fatal("跨副本累计第 5 次失败应触发锁定（#143 核心语义）")
	}

	// ②锁跨副本可见：A 侧 checkLocked 也必须命中（内存形态做不到）
	if locked, _ := replicaA.checkLocked(ctx, keys...); !locked {
		t.Fatal("B 侧锁定后 A 侧必须同样视为锁定（锁共享）")
	}

	// ③重启语义：新实例（空内存）同库仍锁
	replicaC := newLoginBruteGuardWithStore(nowFn, auth)
	if locked, _ := replicaC.checkLocked(ctx, keys...); !locked {
		t.Fatal("锁态应持久（重启后新实例仍锁）")
	}

	// ④成功清零共享态
	replicaC.recordSuccess(ctx, keys...)
	if locked, _ := replicaB.checkLocked(ctx, keys...); !locked {
		// 冷却未到但记录已删——成功登录即清
	} else {
		t.Fatal("recordSuccess 应清除共享锁态")
	}
}
