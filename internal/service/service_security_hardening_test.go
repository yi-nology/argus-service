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
	"github.com/yi-nology/argus/internal/tenant"
)

// TestNonDefaultTenantAdminCannotManageInstanceResources 验证非 default 租户的 admin
// 不得越权读写全实例共享平台账户与跨租户准入矩阵。
func TestNonDefaultTenantAdminCannotManageInstanceResources(t *testing.T) {
	store, err := storage.Open(filepath.Join(t.TempDir(), "sec.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	svc := &Service{Store: store, Cfg: &config.Config{}, Log: logx.Nop()}

	// 子租户 tenant-b 的 admin 会话
	ctxSub := tenant.NewContext(context.Background(), "tenant-b")
	ctxSub = ContextWithScope(ctxSub, "admin")
	ctxSub = ContextWithSession(ctxSub, "sub-admin", storage.RoleAdmin)

	if _, code := svc.ListPlatformAccounts(ctxSub); code != http.StatusForbidden {
		t.Fatalf("子租户 admin 列平台账户应返回 403，实际=%d", code)
	}
	if _, code := svc.CreatePlatformAccount(ctxSub, PlatformAccountInput{
		Key: "gitlab", Name: "Hack", BaseURL: "https://evil.local", Token: "tok",
	}); code != http.StatusForbidden {
		t.Fatalf("子租户 admin 创建平台账户应返回 403，实际=%d", code)
	}
	if _, code := svc.DeletePlatformAccount(ctxSub, "gitlab"); code != http.StatusForbidden {
		t.Fatalf("子租户 admin 删除平台账户应返回 403，实际=%d", code)
	}
	if _, code := svc.ListKnownTenants(ctxSub); code != http.StatusForbidden {
		t.Fatalf("子租户 admin 查租户清单应返回 403，实际=%d", code)
	}
	if _, code := svc.TenantPlatformMatrix(ctxSub); code != http.StatusForbidden {
		t.Fatalf("子租户 admin 查准入矩阵应返回 403，实际=%d", code)
	}
	if _, code := svc.SetTenantPlatform(ctxSub, "default", "gitlab", false); code != http.StatusForbidden {
		t.Fatalf("子租户 admin 修改他租户开关应返回 403，实际=%d", code)
	}
	me, code := svc.AuthMe(ctxSub)
	if code != http.StatusOK || me == nil || me.Permissions == nil {
		t.Fatalf("AuthMe 失败: code=%d", code)
	}
	if me.Permissions.ManageInstance {
		t.Fatal("非 default 租户 admin 的 ManageInstance 必须为 false")
	}
	if !me.Permissions.ManageMembership || !me.Permissions.ReadAudit {
		t.Fatal("非 default 租户 admin 应保留本租户 ManageMembership 与 ReadAudit")
	}
}

// TestAuditorRoleCanReadAuditAndPermissionsAlign 验证 auditor 角色拥有 ReadAudit 权限
// 且能读本租户审计日志，而 viewer/maintainer 不可越权读审计。
func TestAuditorRoleCanReadAuditAndPermissionsAlign(t *testing.T) {
	store, err := storage.Open(filepath.Join(t.TempDir(), "aud.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	svc := &Service{Store: store, Cfg: &config.Config{}, Log: logx.Nop()}

	ctxAud := ContextWithSession(ContextWithScope(context.Background(), "read"), "aud1", storage.RoleAuditor)
	me, code := svc.AuthMe(ctxAud)
	if code != http.StatusOK || !me.Permissions.ReadAudit {
		t.Fatalf("auditor 的 ReadAudit 必须为 true，got code=%d perms=%+v", code, me.Permissions)
	}
	if _, code := svc.ListAudits(ctxAud, &argus.ListAuditsRequest{}); code != http.StatusOK {
		t.Fatalf("auditor 应允许调用 GET /audit，实际=%d", code)
	}

	ctxViewer := ContextWithSession(ContextWithScope(context.Background(), "read"), "v1", storage.RoleViewer)
	if _, code := svc.ListAudits(ctxViewer, &argus.ListAuditsRequest{}); code != http.StatusForbidden {
		t.Fatalf("viewer 不得访问审计日志，实际=%d", code)
	}
	ctxMaint := ContextWithSession(ContextWithScope(context.Background(), "admin"), "m1", storage.RoleMaintainer)
	if _, code := svc.ListAudits(ctxMaint, &argus.ListAuditsRequest{}); code != http.StatusForbidden {
		t.Fatalf("maintainer 不得访问审计日志，实际=%d", code)
	}
}

// TestAcceptInviteEnforcesPresetUsername 验证邀请指定预定用户名后，不可用其他用户名注册。
func TestAcceptInviteEnforcesPresetUsername(t *testing.T) {
	store, err := storage.Open(filepath.Join(t.TempDir(), "inv.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	ctx := context.Background()

	tok, _, err := store.Auths().CreateInvite(ctx, storage.RoleOperator, "alice", "admin", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Auths().AcceptInvite(ctx, tok, "bob", "StrongPass123!"); err == nil {
		t.Fatal("预定用户名 alice 的邀请被 bob 接受时必须拒绝")
	}
	u, err := store.Auths().AcceptInvite(ctx, tok, "alice", "StrongPass123!")
	if err != nil || u == nil || u.Username != "alice" {
		t.Fatalf("匹配预定用户名应成功注册: u=%+v err=%v", u, err)
	}
}
