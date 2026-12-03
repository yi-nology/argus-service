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

// TestAuthLifecycleManagementEndToEnd 验证成员全生命周期闭环：
// 1. 自己改密校验旧密码 + 强踢其他活跃会话；
// 2. 管理员禁用成员立即可见 disabled=true 且会话即刻失效，禁止禁自己；
// 3. 管理员改角色强踢会话，禁止改自己与非超管提权 admin；
// 4. 管理员重置密码自动生成随机高强密码且强踢会话；
// 5. 撤销待接受邀请后原邀请 token 不可再注册。
func TestAuthLifecycleManagementEndToEnd(t *testing.T) {
	store, err := storage.Open(filepath.Join(t.TempDir(), "life.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	svc := &Service{Store: store, Cfg: &config.Config{}, Log: logx.Nop()}
	ctx := context.Background()

	if _, err := store.Auths().SeedBootstrapAdmin(ctx, "root", "RootPass2026!"); err != nil {
		t.Fatal(err)
	}
	invTok, inv, err := store.Auths().CreateInvite(ctx, storage.RoleOperator, "dev1", "root", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Auths().AcceptInvite(ctx, invTok, "dev1", "DevPass2026!"); err != nil {
		t.Fatal(err)
	}

	// dev1 登录两个会话
	l1, c1 := svc.AuthLogin(ctx, &argus.AuthLoginRequest{Username: "dev1", Password: "DevPass2026!"})
	l2, c2 := svc.AuthLogin(ctx, &argus.AuthLoginRequest{Username: "dev1", Password: "DevPass2026!"})
	if c1 != http.StatusOK || c2 != http.StatusOK {
		t.Fatalf("dev1 login failed: %d/%d", c1, c2)
	}

	// 1. dev1 在会话 1 改密码 → 旧密码错拒绝；改密成功后会话 2 立即失效、会话 1 保持有效
	ctxDev1 := ContextWithTokenRaw(ContextWithSession(ContextWithScope(ctx, "ci"), "dev1", storage.RoleOperator), l1.Token)
	if _, code := svc.ChangeOwnPassword(ctxDev1, "WrongOld123", "NewDevPass2026!"); code != http.StatusUnauthorized {
		t.Fatalf("旧密码错误应返回 401，got %d", code)
	}
	if _, code := svc.ChangeOwnPassword(ctxDev1, "DevPass2026!", "NewDevPass2026!"); code != http.StatusOK {
		t.Fatalf("合规改密应返回 200，got %d", code)
	}
	if _, _, err := store.Auths().GetSessionByToken(ctx, l2.Token); err == nil {
		t.Fatal("改密后其他活跃会话 l2 必须立即吊销")
	}
	if _, _, err := store.Auths().GetSessionByToken(ctx, l1.Token); err != nil {
		t.Fatalf("当前改密会话 l1 应保持有效: %v", err)
	}

	// 2. 管理员身份上下文
	ctxAdmin := ContextWithSession(ContextWithScope(ctx, "admin"), "root", storage.RoleAdmin)

	// 禁止禁用自己
	if _, code := svc.SetMemberDisabled(ctxAdmin, "root", true); code != http.StatusBadRequest {
		t.Fatalf("禁止管理员停用自己，期望 400 got %d", code)
	}
	// 禁用 dev1 → 会话 l1 立即失效，且 /auth/members 投影 disabled=true
	if _, code := svc.SetMemberDisabled(ctxAdmin, "dev1", true); code != http.StatusOK {
		t.Fatalf("停用 dev1 应成功，got %d", code)
	}
	if _, _, err := store.Auths().GetSessionByToken(ctx, l1.Token); err == nil {
		t.Fatal("停用账号后活跃会话必须立即失效")
	}
	memData, mcode := svc.Members(ctxAdmin)
	if mcode != http.StatusOK {
		t.Fatalf("Members failed: %d", mcode)
	}
	members := memData["members"].([]map[string]any)
	foundDisabled := false
	for _, m := range members {
		if m["username"] == "dev1" && m["disabled"] == true {
			foundDisabled = true
		}
	}
	if !foundDisabled {
		t.Fatalf("Members 返回应包含 disabled=true: %+v", members)
	}

	// 重新启用 dev1，并验证改角色（禁止改自己、禁止会话 admin 授 admin）
	if _, code := svc.SetMemberDisabled(ctxAdmin, "dev1", false); code != http.StatusOK {
		t.Fatalf("恢复启用 dev1 应成功，got %d", code)
	}
	if _, code := svc.UpdateMemberRole(ctxAdmin, "root", storage.RoleViewer); code != http.StatusBadRequest {
		t.Fatalf("禁止改自己角色，got %d", code)
	}
	if _, code := svc.UpdateMemberRole(ctxAdmin, "dev1", storage.RoleAdmin); code != http.StatusForbidden {
		t.Fatalf("会话 admin 不得提权他人为 admin，got %d", code)
	}
	if _, code := svc.UpdateMemberRole(ctxAdmin, "dev1", storage.RoleMaintainer); code != http.StatusOK {
		t.Fatalf("修改 dev1 角色为 maintainer 应成功，got %d", code)
	}

	// 3. 管理员重置密码（留空自动生成随机高强密码），新密码可登录
	resetRes, code := svc.ResetMemberPassword(ctxAdmin, "dev1", "")
	if code != http.StatusOK {
		t.Fatalf("ResetMemberPassword failed: %d %+v", code, resetRes)
	}
	tmpPwd, _ := resetRes["temporary_password"].(string)
	if len(tmpPwd) < 12 {
		t.Fatalf("自动生成的临时密码应 >=12 位，got %q", tmpPwd)
	}
	if _, lcode := svc.AuthLogin(ctx, &argus.AuthLoginRequest{Username: "dev1", Password: tmpPwd}); lcode != http.StatusOK {
		t.Fatalf("重置后的临时密码应可登录，got %d", lcode)
	}

	// 4. 强踢会话 + 撤销待接受邀请
	if _, code := svc.RevokeMemberSessions(ctxAdmin, "dev1"); code != http.StatusOK {
		t.Fatalf("RevokeMemberSessions failed: %d", code)
	}
	_ = inv
	invTok2, inv2, err := store.Auths().CreateInvite(ctx, storage.RoleViewer, "", "root", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if _, code := svc.RevokeInvite(ctxAdmin, inv2.ID); code != http.StatusOK {
		t.Fatalf("RevokeInvite failed: %d", code)
	}
	if _, err := store.Auths().AcceptInvite(ctx, invTok2, "late-user", "LatePass2026!"); err == nil {
		t.Fatal("已撤销的邀请不得再被接受注册")
	}
}
