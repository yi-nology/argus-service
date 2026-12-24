package service

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/oekit/logx"

	argus "github.com/yi-nology/argus/biz/model/argus"
	"github.com/yi-nology/argus/internal/config"
	"github.com/yi-nology/argus/internal/storage"
)

// TestAuthLogoutInvalidSessionNotRevoked 已失效/不存在的会话登出必须返回
// revoked=false（#314）：RevokeSession 的 0 行更新此前被当成成功。
func TestAuthLogoutInvalidSessionNotRevoked(t *testing.T) {
	store, err := storage.Open(filepath.Join(t.TempDir(), "logout.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	svc := &Service{Store: store, Cfg: &config.Config{}, Log: logx.Nop()}
	ctx := context.Background()
	resp, code := authLogout(svc, ContextWithTokenRaw(ctx, "no-such-token"))
	if code != 200 {
		t.Fatalf("logout 状态码 = %d, want 200", code)
	}
	out, ok := resp.(*argus.AuthLogoutResponse)
	if !ok || out == nil {
		t.Fatalf("logout 响应类型异常: %T", resp)
	}
	if out.Revoked {
		t.Fatal("不存在的会话登出不得返回 revoked=true")
	}

	// 先吊销一次，再对同一 token 登出：第二次应如实返回 revoked=false。
	tok, _, err := store.Auths().CreateSession(ctx, "u-logout", storage.RoleAdmin, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	resp1, code1 := authLogout(svc, ContextWithTokenRaw(ctx, tok))
	if out1, ok := resp1.(*argus.AuthLogoutResponse); code1 != 200 || !ok || !out1.Revoked {
		t.Fatalf("有效会话首次登出应 revoked=true: code=%d resp=%#v", code1, resp1)
	}
	resp2, code2 := authLogout(svc, ContextWithTokenRaw(ctx, tok))
	if out2, ok := resp2.(*argus.AuthLogoutResponse); code2 != 200 || !ok || out2.Revoked {
		t.Fatalf("已吊销会话再次登出应 revoked=false: code=%d resp=%#v", code2, resp2)
	}
}
