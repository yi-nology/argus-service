package admin

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yi-nology/argus/internal/storage"
)

func TestAdminResetPasswordCommand(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "admin.db")
	st, err := storage.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := st.Auths().SeedBootstrapAdmin(ctx, "root", "OldRootPass2026!"); err != nil {
		t.Fatal(err)
	}
	_ = st.Close()

	var out, errBuf bytes.Buffer
	code := runWith([]string{"reset-password", "--user", "root", "--password", "NewRootPass2026!", "--dsn", dbPath}, &out, &errBuf)
	if code != 0 {
		t.Fatalf("reset-password failed: code=%d stderr=%s", code, errBuf.String())
	}

	st2, err := storage.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st2.Close() }()
	if _, err := st2.Auths().VerifyLogin(ctx, "root", "OldRootPass2026!"); err == nil {
		t.Fatal("旧密码必须失效")
	}
	if _, err := st2.Auths().VerifyLogin(ctx, "root", "NewRootPass2026!"); err != nil {
		t.Fatalf("新密码登录失败: %v", err)
	}

	// 自动生成随机强密码路径
	out.Reset()
	errBuf.Reset()
	code2 := runWith([]string{"reset-password", "--user", "root", "--dsn", dbPath}, &out, &errBuf)
	if code2 != 0 || !strings.Contains(out.String(), "临时密码") {
		t.Fatalf("自动生成临时密码失败: code=%d out=%s err=%s", code2, out.String(), errBuf.String())
	}

	// 显式绑定 SSO 身份（替代按用户名自动首绑）；已绑身份不得被再次覆盖。
	out.Reset()
	errBuf.Reset()
	code3 := runWith([]string{"bind-sso", "--user", "root", "--issuer", "https://zeus.example", "--subject", "sub-1", "--dsn", dbPath}, &out, &errBuf)
	if code3 != 0 {
		t.Fatalf("bind-sso failed: code=%d out=%s err=%s", code3, out.String(), errBuf.String())
	}
	u, err := st2.Auths().GetUserByUsername(ctx, "root")
	if err != nil || u.SSOIssuer != "https://zeus.example" || u.SSOSubject != "sub-1" {
		t.Fatalf("bind-sso 未落库: u=%+v err=%v", u, err)
	}
	out.Reset()
	errBuf.Reset()
	if code4 := runWith([]string{"bind-sso", "--user", "root", "--issuer", "https://zeus.example", "--subject", "sub-2", "--dsn", dbPath}, &out, &errBuf); code4 == 0 {
		t.Fatal("已绑定账号不应允许覆盖为其他 subject")
	}
}
