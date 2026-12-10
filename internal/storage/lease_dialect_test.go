package storage

import (
	"context"
	"testing"
	"time"
)

// TestLeaseTryAcquireRelease 租约语义三方言一致：抢占 → 他人被拒 → 本人续约 →
// 释放后可再获取。PG 形态（R3 收编）委托 oagentkit/queue/pglease——额外断言
// 租约行落在 agentkit_lease 表（手写 leader_leases 路径不再参与）。
func TestLeaseTryAcquireRelease(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	key := "test:lease:" + t.Name()

	if ok, err := s.TryAcquire(ctx, key, "holder-a", time.Minute); err != nil || !ok {
		t.Fatalf("首次获取应成功: ok=%v err=%v", ok, err)
	}
	if ok, err := s.TryAcquire(ctx, key, "holder-b", time.Minute); err != nil || ok {
		t.Fatalf("他人持有未过期应被拒: ok=%v err=%v", ok, err)
	}
	if ok, err := s.TryAcquire(ctx, key, "holder-a", time.Minute); err != nil || !ok {
		t.Fatalf("本人续约应成功: ok=%v err=%v", ok, err)
	}
	if err := s.Release(ctx, key, "holder-a"); err != nil {
		t.Fatalf("释放: %v", err)
	}
	if ok, err := s.TryAcquire(ctx, key, "holder-b", time.Minute); err != nil || !ok {
		t.Fatalf("释放后他人应可获取: ok=%v err=%v", ok, err)
	}

	if s.dialect == DialectPostgres {
		var n int64
		if err := s.db.Raw(
			"SELECT COUNT(*) FROM agentkit_lease WHERE key = ?", key).Scan(&n).Error; err != nil {
			t.Fatalf("查询 agentkit_lease: %v", err)
		}
		if n == 0 {
			t.Fatalf("PG 形态租约应落在 agentkit_lease 表（pglease 委托面）")
		}
	}
}

// forceLeaseHolder 方言分流直改租约 holder（模拟他实例夺锁；不触 expires——
// 夺锁方已续约的形态）。PG 走 pglease 表 agentkit_lease（列 key），其余走
// leader_leases（列 lease_key）。
func forceLeaseHolder(t *testing.T, s *Store, key, holder string) {
	t.Helper()
	var err error
	if s.dialect == DialectPostgres {
		err = s.db.Exec("UPDATE agentkit_lease SET holder = ? WHERE key = ?", holder, key).Error
	} else {
		err = s.db.Exec("UPDATE leader_leases SET holder = ? WHERE lease_key = ?", holder, key).Error
	}
	if err != nil {
		t.Fatalf("直改租约 holder: %v", err)
	}
}

// expireLease 方言分流把租约过期时间置到过去（模拟持有者失联）。
func expireLease(t *testing.T, s *Store, key string) {
	t.Helper()
	past := time.Now().UTC().Add(-time.Second)
	var err error
	if s.dialect == DialectPostgres {
		err = s.db.Exec("UPDATE agentkit_lease SET expires_at = ? WHERE key = ?", past, key).Error
	} else {
		err = s.db.Exec("UPDATE leader_leases SET expires_at = ? WHERE lease_key = ?", past, key).Error
	}
	if err != nil {
		t.Fatalf("直改租约过期时间: %v", err)
	}
}
