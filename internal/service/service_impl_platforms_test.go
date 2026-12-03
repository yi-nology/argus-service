// service_impl_platforms_test.go —— 平台账户管理面契约（v8.11.0）：
// admin 面 200 + 凭据零投影（has_* 布尔）；maintainer 403；凭据留空=保持原值；
// 写后 cfg 覆盖即热生效。

package service

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/yi-nology/argus/internal/config"
	"github.com/yi-nology/argus/internal/storage"
)

func platformsAdminCtx() context.Context {
	return ContextWithSession(ContextWithScope(context.Background(), "admin"), "root", storage.RoleAdmin)
}

func platformsMaintainerCtx() context.Context {
	return ContextWithSession(ContextWithScope(context.Background(), "admin"), "alice", storage.RoleMaintainer)
}

func TestPlatformsAdminGate(t *testing.T) {
	st := openVisStore(t)
	s := &Service{Cfg: &config.Config{Platforms: map[string]config.PlatformConfig{}}, Store: st}
	ctx := platformsMaintainerCtx()
	if _, code := s.ListPlatformAccounts(ctx); code != http.StatusForbidden {
		t.Fatalf("maintainer list status = %d, want 403", code)
	}
	if _, code := s.CreatePlatformAccount(ctx, PlatformAccountInput{Key: "gitea", Name: "x", Token: "t"}); code != http.StatusForbidden {
		t.Fatalf("maintainer create status = %d, want 403", code)
	}
	if _, code := s.DeletePlatformAccount(ctx, "gitea"); code != http.StatusForbidden {
		t.Fatalf("maintainer delete status = %d, want 403", code)
	}
}

func TestPlatformsCRUDAndMasking(t *testing.T) {
	st := openVisStore(t)
	cfg := &config.Config{Platforms: map[string]config.PlatformConfig{}}
	s := &Service{Cfg: cfg, Store: st}
	ctx := platformsAdminCtx()

	// 新建：token 必填 + 写后 cfg 热覆盖。
	data, code := s.CreatePlatformAccount(ctx, PlatformAccountInput{
		Key: "Gitea", Name: "公司 Gitea", BaseURL: "https://git.example.com",
		Token: "tok-secret-1", Secret: "hook-secret-1", SkipTLS: true,
	})
	if code != http.StatusOK {
		t.Fatalf("create status = %d data=%v", code, data)
	}
	if pc, ok := cfg.Platform("gitea"); !ok || pc.Token != "tok-secret-1" {
		t.Fatalf("cfg 热覆盖失败：%+v ok=%v", pc, ok)
	}

	// 重名 409。
	if _, code := s.CreatePlatformAccount(ctx, PlatformAccountInput{Key: "gitea", Name: "y", Token: "t"}); code != http.StatusConflict {
		t.Fatalf("dup create status = %d, want 409", code)
	}
	// 非词表 key 400。
	if _, code := s.CreatePlatformAccount(ctx, PlatformAccountInput{Key: "mygit", Name: "y", Token: "t"}); code != http.StatusBadRequest {
		t.Fatalf("bad key status = %d, want 400", code)
	}

	// 列表：凭据零投影（只出 has_* 布尔）。
	data, code = s.ListPlatformAccounts(ctx)
	if code != http.StatusOK {
		t.Fatalf("list status = %d", code)
	}
	list := data["platforms"].([]PlatformAccountView)
	if len(list) != 1 {
		t.Fatalf("list 数 = %d, want 1", len(list))
	}
	v := list[0]
	if !v.HasToken || !v.HasSecret || !v.SkipTLS {
		t.Fatalf("has_* 投影错：%+v", v)
	}
	if strings.Contains(viewString(v), "tok-secret-1") || strings.Contains(viewString(v), "hook-secret-1") {
		t.Fatal("视图不得回显凭据明文")
	}

	// 更新：凭据留空=保持原值。
	data, code = s.UpdatePlatformAccount(ctx, "gitea", PlatformAccountInput{
		Name: "公司 Gitea（改名）", BaseURL: "https://git.example.com", TokenStyle: "bearer",
	})
	if code != http.StatusOK {
		t.Fatalf("update status = %d data=%v", code, data)
	}
	row, err := st.GetPlatformAccount(ctx, "gitea")
	if err != nil || row == nil {
		t.Fatalf("reread err=%v", err)
	}
	if row.Token != "tok-secret-1" || row.Secret != "hook-secret-1" {
		t.Fatal("凭据留空必须保持原值")
	}
	if row.Name != "公司 Gitea（改名）" || row.TokenStyle != "bearer" {
		t.Fatalf("可写字段未更新：%+v", row)
	}

	// 删除：cfg 同步摘除。
	_, code = s.DeletePlatformAccount(ctx, "gitea")
	if code != http.StatusOK {
		t.Fatalf("delete status = %d", code)
	}
	if _, ok := cfg.Platform("gitea"); ok {
		t.Fatal("删除后 cfg 应摘除")
	}
}

// viewString 视图序列化（断言零投影用）。
func viewString(v PlatformAccountView) string {
	var b strings.Builder
	b.WriteString(v.Key + v.Name + v.Type + v.BaseURL + v.TokenStyle +
		v.LastTestAt + v.LastTestResult + v.UpdatedAt)
	return b.String()
}

func TestPlatformsTokenStyleValidation(t *testing.T) {
	st := openVisStore(t)
	s := &Service{Cfg: &config.Config{Platforms: map[string]config.PlatformConfig{}}, Store: st}
	ctx := platformsAdminCtx()
	if _, code := s.CreatePlatformAccount(ctx, PlatformAccountInput{
		Key: "gitea", Name: "x", Token: "t", TokenStyle: "weird",
	}); code != http.StatusBadRequest {
		t.Fatalf("bad token_style status = %d, want 400", code)
	}
}

func TestDeployedPlatformsDefaultFirst(t *testing.T) {
	st := openVisStore(t)
	cfg := &config.Config{Platforms: map[string]config.PlatformConfig{
		"gitea":  {Token: "a"},
		"gitlab": {Token: "b"},
	}}
	s := &Service{Cfg: cfg, Store: st}
	ctx := platformsAdminCtx()
	if _, code := s.CreatePlatformAccount(ctx, PlatformAccountInput{
		Key: "gitlab", Name: "GL", Token: "b", IsDefault: true,
	}); code != http.StatusOK {
		t.Fatal("seed default failed")
	}
	// SupportedPlatforms 序是 gitea 在前；is_default=gitlab 应前置。
	out := deployedPlatforms(s, ctx, platformAccessSet(s, ctx))
	if len(out) < 2 || out[0] != "gitlab" {
		t.Fatalf("default 未前置：%v", out)
	}
}
