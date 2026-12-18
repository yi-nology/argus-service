package storage

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestSSOEphemeralConsumeOnceAndExpiry(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "sso.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	ctx := context.Background()
	auths := st.Auths()

	if err := auths.PutSSOEphemeral(ctx, SSOKindState, "state-1", `{"verifier":"v"}`, time.Minute); err != nil {
		t.Fatal(err)
	}
	payload, ok, err := auths.ConsumeSSOEphemeral(ctx, SSOKindState, "state-1")
	if err != nil || !ok || payload != `{"verifier":"v"}` {
		t.Fatalf("首次消费失败: ok=%v payload=%q err=%v", ok, payload, err)
	}
	if _, ok, err := auths.ConsumeSSOEphemeral(ctx, SSOKindState, "state-1"); err != nil || ok {
		t.Fatalf("重放应失败: ok=%v err=%v", ok, err)
	}

	if err := auths.PutSSOEphemeral(ctx, SSOKindExchange, "code-expired", "x", -time.Second); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := auths.ConsumeSSOEphemeral(ctx, SSOKindExchange, "code-expired"); err != nil || ok {
		t.Fatalf("过期票据应拒绝: ok=%v err=%v", ok, err)
	}

	// 同 key 覆盖写：后值生效。
	_ = auths.PutSSOEphemeral(ctx, SSOKindState, "dup", "old", time.Minute)
	_ = auths.PutSSOEphemeral(ctx, SSOKindState, "dup", "new", time.Minute)
	if p, ok, err := auths.ConsumeSSOEphemeral(ctx, SSOKindState, "dup"); err != nil || !ok || p != "new" {
		t.Fatalf("覆盖写失败: ok=%v p=%q err=%v", ok, p, err)
	}
}

func TestSSOEphemeralConcurrentConsumeOnce(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "sso.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	ctx := context.Background()
	if err := st.Auths().PutSSOEphemeral(ctx, SSOKindExchange, "ticket", "tok", time.Minute); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	success := make(chan bool, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, ok, err := st.Auths().ConsumeSSOEphemeral(ctx, SSOKindExchange, "ticket")
			if err != nil {
				t.Errorf("consume: %v", err)
			}
			success <- ok
		}()
	}
	wg.Wait()
	close(success)
	n := 0
	for ok := range success {
		if ok {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("并发消费应只成功一次，实际 %d", n)
	}
}

// TestSSOEphemeralTwoInstances 模拟双副本：两个 Store 实例共享同一库，A 写 B 消费。
func TestSSOEphemeralTwoInstances(t *testing.T) {
	dsn := filepath.Join(t.TempDir(), "shared.db")
	a, err := Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = a.Close() }()
	b, err := Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = b.Close() }()
	ctx := context.Background()
	if err := a.Auths().PutSSOEphemeral(ctx, SSOKindState, "shared-state", "p", time.Minute); err != nil {
		t.Fatal(err)
	}
	if p, ok, err := b.Auths().ConsumeSSOEphemeral(ctx, SSOKindState, "shared-state"); err != nil || !ok || p != "p" {
		t.Fatalf("跨 Store 消费失败: ok=%v p=%q err=%v", ok, p, err)
	}
}

func TestUserSSOSubjectBinding(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "binding.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	ctx := context.Background()
	auths := st.Auths()
	u := &User{Username: "alice", Role: RoleViewer, Salt: "s", PasswordHash: "h"}
	if err := auths.CreateUser(ctx, u); err != nil {
		t.Fatal(err)
	}
	if _, err := auths.GetUserBySSOSubject(ctx, "https://zeus.example", "sub-1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("未绑定应 ErrNotFound, got %v", err)
	}
	if ok, err := auths.BindSSOSubject(ctx, u.ID, "https://zeus.example", "sub-1"); err != nil || !ok {
		t.Fatalf("首次绑定失败: ok=%v err=%v", ok, err)
	}
	got, err := auths.GetUserBySSOSubject(ctx, "https://zeus.example", "sub-1")
	if err != nil || got.ID != u.ID {
		t.Fatalf("按 subject 查用户失败: got=%+v err=%v", got, err)
	}
	if ok, err := auths.BindSSOSubject(ctx, u.ID, "https://zeus.example", "sub-2"); err != nil || ok {
		t.Fatalf("已绑定用户不得被其他 sub 覆盖: ok=%v err=%v", ok, err)
	}
	if _, err := auths.GetUserBySSOSubject(ctx, "https://other.example", "sub-1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("issuer 不同不得命中: %v", err)
	}
}
