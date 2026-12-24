// auth_logout_internal_test.go —— /auth/logout raw token 解析口径（#314）：
// scheme 大小写不敏感与额外空白必须与鉴权中间件 StripBearer 一致，否则
// 未规范化 Authorization 头通过鉴权却在登出时吊销不到真实会话。
package argus

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/oekit/logx"

	"github.com/yi-nology/argus/internal/config"
	"github.com/yi-nology/argus/internal/service"
	"github.com/yi-nology/argus/internal/storage"
)

func TestAuthLogoutAcceptsNonCanonicalAuthorizationHeader(t *testing.T) {
	store, err := storage.Open(filepath.Join(t.TempDir(), "handler-logout.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	oldSvc := Svc
	Svc = &service.Service{Store: store, Cfg: &config.Config{}, Log: logx.Nop()}
	t.Cleanup(func() { Svc = oldSvc })

	for _, header := range []string{"bearer ", "Bearer  "} {
		tok, _, err := store.Auths().CreateSession(context.Background(), "u-handler", storage.RoleAdmin, time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		c := app.NewContext(0)
		c.Request.Header.Set("Authorization", header+tok)
		AuthLogout(context.Background(), c)
		if c.Response.StatusCode() != 200 {
			t.Fatalf("header %q 登出状态 = %d, want 200", header, c.Response.StatusCode())
		}
		if !strings.Contains(string(c.Response.Body()), `"revoked":true`) {
			t.Fatalf("header %q 登出响应应 revoked=true: %s", header, c.Response.Body())
		}
		if _, _, err := store.Auths().GetSessionByToken(context.Background(), tok); err == nil {
			t.Fatalf("header %q 登出后会话仍有效（raw token 解析错位）", header)
		}
	}
}
