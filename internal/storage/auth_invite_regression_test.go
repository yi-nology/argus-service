// auth_invite_regression_test.go —— #299 回归：AcceptInvite 必须事务化并
// 原子占用邀请（条件 UPDATE + RowsAffected），并发不可重复使用同一邀请。

package storage

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"
)

// TestAcceptInviteFailedUpdateDoesNotLeakUser：Create 与占用必须同事务。
// 用触发器让邀请 UPDATE 失败——旧实现先建用户后更新，会留下孤儿用户。
func TestAcceptInviteFailedUpdateDoesNotLeakUser(t *testing.T) {
	st := openAuthStore(t)
	ctx := context.Background()
	token, _, err := st.Auths().CreateInvite(ctx, RoleOperator, "alice-trigger", "root", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.db.Exec("CREATE TRIGGER reject_invite_update BEFORE UPDATE ON invites " +
		"BEGIN SELECT RAISE(ABORT, 'invite update blocked'); END;").Error; err != nil {
		t.Fatalf("create trigger: %v", err)
	}
	if _, err := st.Auths().AcceptInvite(ctx, token, "alice-trigger", "ArgusPass2026!"); err == nil {
		t.Fatal("UPDATE 失败时 AcceptInvite 应返回错误")
	}
	var n int64
	if err := st.db.WithContext(ctx).Model(&User{}).Where("username = ?", "alice-trigger").Count(&n).Error; err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("邀请占用失败却残留 %d 个已建用户（非事务半截态）", n)
	}
}

// TestAcceptInviteCreateFailureRollsBackInvite：建用户失败（重名）必须回滚邀请占用。
func TestAcceptInviteCreateFailureRollsBackInvite(t *testing.T) {
	st := openAuthStore(t)
	ctx := context.Background()
	if err := st.Auths().CreateUser(ctx, &User{Username: "taken", PasswordHash: "x", Salt: "s", Role: RoleViewer}); err != nil {
		t.Fatal(err)
	}
	token, inv, err := st.Auths().CreateInvite(ctx, RoleViewer, "", "root", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Auths().AcceptInvite(ctx, token, "taken", "ArgusPass2026!"); err == nil {
		t.Fatal("重名用户应失败")
	}
	var got Invite
	if err := st.db.WithContext(ctx).Where("id = ?", inv.ID).First(&got).Error; err != nil {
		t.Fatal(err)
	}
	if got.UsedAt != nil {
		t.Fatalf("建用户失败后邀请应回滚为未使用, used_at=%v", got.UsedAt)
	}
	if _, err := st.Auths().AcceptInvite(ctx, token, "fresh", "ArgusPass2026!"); err != nil {
		t.Fatalf("回滚后可重新接受邀请: %v", err)
	}
}

// TestAcceptInviteConcurrentSingleUse：并发接受同一邀请只能成功一次。
func TestAcceptInviteConcurrentSingleUse(t *testing.T) {
	st := openAuthStore(t)
	ctx := context.Background()
	token, inv, err := st.Auths().CreateInvite(ctx, RoleOperator, "", "root", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	const n = 8
	start := make(chan struct{})
	var wg sync.WaitGroup
	var mu sync.Mutex
	success := 0
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			u, err := st.Auths().AcceptInvite(ctx, token, fmt.Sprintf("racer-%d", i), "ArgusPass2026!")
			if err == nil && u != nil {
				mu.Lock()
				success++
				mu.Unlock()
			}
		}(i)
	}
	close(start)
	wg.Wait()
	if success != 1 {
		t.Fatalf("并发 AcceptInvite 成功 %d 次, want 1", success)
	}
	var users int64
	if err := st.db.WithContext(ctx).Model(&User{}).Where("username LIKE ?", "racer-%").Count(&users).Error; err != nil {
		t.Fatal(err)
	}
	if users != 1 {
		t.Fatalf("一次性邀请并发后创建 %d 个用户, want 1", users)
	}
	var got Invite
	if err := st.db.WithContext(ctx).Where("id = ?", inv.ID).First(&got).Error; err != nil {
		t.Fatal(err)
	}
	if got.UsedAt == nil {
		t.Fatal("邀请应被标记已使用")
	}
}
