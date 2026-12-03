// service_tenant_platforms_test.go —— v9.7.0 平台账户实例化 + 租户准入契约：
// 合并视图、env 字段级继承、删覆盖回退、单默认、准入优先级、矩阵与建任务拒绝。

package service

import (
	"context"
	"net/http"
	"testing"

	argus "github.com/yi-nology/argus/biz/model/argus"
	"github.com/yi-nology/argus/internal/config"
	"github.com/yi-nology/argus/internal/domain"
	"github.com/yi-nology/argus/internal/storage"
	"github.com/yi-nology/argus/internal/tenant"
)

func platformTestService(t *testing.T) (*Service, *storage.Store) {
	t.Helper()
	st := openVisStore(t)
	cfg := &config.Config{Platforms: map[string]config.PlatformConfig{
		"gitlab": {BaseURL: "https://env.gitlab", Token: "env-gitlab", ConditionalRequests: true},
		"gitea":  {Token: "env-gitea"},
	}}
	return &Service{Cfg: cfg, Store: st}, st
}

func findView(views []PlatformAccountView, key string) *PlatformAccountView {
	for i := range views {
		if views[i].Key == key {
			return &views[i]
		}
	}
	return nil
}

// TestPlatformAccountsMergedView 列表 = DB 账户 + 仅 env 装配（source 标记）。
func TestPlatformAccountsMergedView(t *testing.T) {
	s, _ := platformTestService(t)
	ctx := platformsAdminCtx()

	data, code := s.ListPlatformAccounts(ctx)
	if code != http.StatusOK {
		t.Fatalf("list code=%d", code)
	}
	views := data["platforms"].([]PlatformAccountView)
	gl := findView(views, "gitlab")
	if gl == nil || gl.Source != "env" || !gl.HasToken {
		t.Fatalf("env-only 视图缺失/来源错：%+v", gl)
	}
	// 创建 gitea 账户覆盖：source=account，env_present=false（测试 cfg 无 env 快照）。
	if _, code := s.CreatePlatformAccount(ctx, PlatformAccountInput{
		Key: "gitea", Name: "Gitea 覆盖", Token: "acct-gitea",
	}); code != http.StatusOK {
		t.Fatalf("create code=%d", code)
	}
	data, _ = s.ListPlatformAccounts(ctx)
	views = data["platforms"].([]PlatformAccountView)
	gt := findView(views, "gitea")
	if gt == nil || gt.Source != "account" || !gt.HasToken {
		t.Fatalf("account 视图缺失/来源错：%+v", gt)
	}
}

// TestPlatformAccountDeleteRestoresEnv 删覆盖 = 回退 env（含 ETag 等 env 字段）。
func TestPlatformAccountDeleteRestoresEnv(t *testing.T) {
	t.Setenv("ARGUS_GITLAB_TOKEN", "env-token")
	t.Setenv("ARGUS_GITLAB_URL", "https://env.example")
	cfg := config.Load()
	st := openVisStore(t)
	s := &Service{Cfg: cfg, Store: st}
	ctx := platformsAdminCtx()

	if _, code := s.CreatePlatformAccount(ctx, PlatformAccountInput{
		Key: "gitlab", Name: "GL 覆盖", Token: "acct-token", BaseURL: "https://acct.example",
	}); code != http.StatusOK {
		t.Fatalf("create code=%d", code)
	}
	pc, _ := cfg.Platform("gitlab")
	if pc.Token != "acct-token" || pc.BaseURL != "https://acct.example" {
		t.Fatalf("覆盖未生效：%+v", pc)
	}
	if !pc.ConditionalRequests {
		t.Fatalf("覆盖丢了 env ConditionalRequests：%+v", pc)
	}
	if _, code := s.DeletePlatformAccount(ctx, "gitlab"); code != http.StatusOK {
		t.Fatalf("delete code=%d", code)
	}
	pc, ok := cfg.Platform("gitlab")
	if !ok || pc.Token != "env-token" || pc.BaseURL != "https://env.example" {
		t.Fatalf("删覆盖未回退 env：%+v ok=%v", pc, ok)
	}
}

// TestPlatformAccountSingleDefault 多账户同时标默认 → 只保留最后写入的一条。
func TestPlatformAccountSingleDefault(t *testing.T) {
	s, st := platformTestService(t)
	ctx := platformsAdminCtx()
	if _, code := s.CreatePlatformAccount(ctx, PlatformAccountInput{
		Key: "gitlab", Name: "GL", Token: "g", IsDefault: true,
	}); code != http.StatusOK {
		t.Fatalf("seed gitlab default code=%d", code)
	}
	if _, code := s.CreatePlatformAccount(ctx, PlatformAccountInput{
		Key: "gitea", Name: "GT", Token: "t", IsDefault: true,
	}); code != http.StatusOK {
		t.Fatalf("seed gitea default code=%d", code)
	}
	rows, err := st.ListPlatformAccounts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	def := ""
	for _, r := range rows {
		if r.IsDefault {
			if def != "" {
				t.Fatalf("出现多个默认：%s 与 %s", def, r.Key)
			}
			def = r.Key
		}
	}
	if def != "gitea" {
		t.Fatalf("默认应为最后写入的 gitea，got %q", def)
	}
}

// TestTenantPlatformAdmissionProfileAndBaseline profile 强制 > 显式开关 > 基线。
func TestTenantPlatformAdmissionProfileAndBaseline(t *testing.T) {
	s, st := platformTestService(t)
	ctx := context.Background() // default 租户

	if _, err := st.CapturePlatformBaselineIfAbsent(ctx, []string{"gitlab"}); err != nil {
		t.Fatal(err)
	}
	if !s.PlatformAllowedForTenant(ctx, "gitlab") {
		t.Fatal("基线内 gitlab 应默认可用")
	}
	if s.PlatformAllowedForTenant(ctx, "gitea") {
		t.Fatal("新平台 gitea 应默认关闭")
	}
	admin := platformsAdminCtx()
	if _, code := s.SetTenantPlatform(admin, "default", "gitea", true); code != http.StatusOK {
		t.Fatalf("enable gitea code=%d", code)
	}
	if !s.PlatformAllowedForTenant(ctx, "gitea") {
		t.Fatal("显式开关启用后应可用")
	}
	if _, code := s.SetTenantPlatform(admin, "default", "gitlab", false); code != http.StatusOK {
		t.Fatalf("disable gitlab code=%d", code)
	}
	if s.PlatformAllowedForTenant(ctx, "gitlab") {
		t.Fatal("显式关闭后应拒绝")
	}
	if _, code := s.ResetTenantPlatform(admin, "default", "gitlab"); code != http.StatusOK {
		t.Fatalf("reset gitlab code=%d", code)
	}
	if !s.PlatformAllowedForTenant(ctx, "gitlab") {
		t.Fatal("恢复基线后应可用")
	}

	// profile 显式凭据：即便显式开关关闭也强制启用。
	s.Cfg.TenantProfiles = map[string]config.TenantProfile{
		"t1": {Platforms: map[string]config.PlatformConfig{"gitea": {Token: "tenant-token"}}},
	}
	if _, code := s.SetTenantPlatform(admin, "t1", "gitea", false); code != http.StatusOK {
		t.Fatalf("disable t1/gitea code=%d", code)
	}
	ctxT1 := tenant.NewContext(context.Background(), "t1")
	if !s.PlatformAllowedForTenant(ctxT1, "gitea") {
		t.Fatal("profile 显式凭据应强制启用")
	}
}

// TestTenantPlatformMatrix 矩阵包含存储租户 + profile-only 租户，profile 列强制。
func TestTenantPlatformMatrix(t *testing.T) {
	s, st := platformTestService(t)
	ctx := context.Background()
	if _, err := st.CapturePlatformBaselineIfAbsent(ctx, []string{"gitlab"}); err != nil {
		t.Fatal(err)
	}
	if _, code := s.SetTenantPlatform(platformsAdminCtx(), "default", "gitea", true); code != http.StatusOK {
		t.Fatalf("set override code=%d", code)
	}
	s.Cfg.TenantProfiles = map[string]config.TenantProfile{
		"t1": {Platforms: map[string]config.PlatformConfig{"gitea": {Token: "tenant-token"}}},
	}
	data, code := s.TenantPlatformMatrix(platformsAdminCtx())
	if code != http.StatusOK {
		t.Fatalf("matrix code=%d", code)
	}
	platforms := data["platforms"].([]string)
	if len(platforms) != 2 {
		t.Fatalf("platforms=%v", platforms)
	}
	tenants := data["tenants"].([]map[string]any)
	ids := map[string]bool{}
	for _, row := range tenants {
		ids[row["id"].(string)] = true
	}
	if !ids["default"] || !ids["t1"] {
		t.Fatalf("矩阵租户缺 default/t1：%v", ids)
	}
	for _, row := range tenants {
		if row["id"].(string) != "t1" {
			continue
		}
		cells := row["cells"].(map[string]TenantPlatformCell)
		if !cells["gitea"].Forced || !cells["gitea"].Enabled {
			t.Fatalf("t1/gitea 应 profile 强制启用：%+v", cells["gitea"])
		}
	}
}

// TestConsoleOptionsTenantFilter deployed_platforms 与 repos 按租户准入过滤。
func TestConsoleOptionsTenantFilter(t *testing.T) {
	s, st := platformTestService(t)
	ctx := context.Background()
	if _, err := st.CapturePlatformBaselineIfAbsent(ctx, []string{"gitlab"}); err != nil {
		t.Fatal(err)
	}
	for _, r := range []storage.TenantRepo{
		{TenantID: "default", Platform: "gitlab", Owner: "o", Repo: "r1"},
		{TenantID: "default", Platform: "gitea", Owner: "o", Repo: "r2"},
	} {
		if err := st.UpsertTenantRepo(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	data, code := s.ConsoleOptions(ctx)
	if code != http.StatusOK {
		t.Fatalf("options code=%d", code)
	}
	deployed := data["deployed_platforms"].([]string)
	if len(deployed) != 1 || deployed[0] != "gitlab" {
		t.Fatalf("deployed_platforms=%v，want [gitlab]", deployed)
	}
	repos := data["repos"].([]argus.RepoOption)
	for _, r := range repos {
		if r.Platform != "gitlab" {
			t.Fatalf("未启用平台仓库透出：%+v", r)
		}
	}
}

// TestCreateTaskDirectTenantPlatformGate 未启用平台拒绝建任务；显式启用后放行。
func TestCreateTaskDirectTenantPlatformGate(t *testing.T) {
	s, st := platformTestService(t)
	ctx := context.Background()
	if _, err := st.CapturePlatformBaselineIfAbsent(ctx, []string{"gitlab"}); err != nil {
		t.Fatal(err)
	}
	if _, code := s.CreateTaskDirect(ctx, domain.TaskKindRequirementCompliance,
		"gitea", "o", "r", "1", nil, false); code != http.StatusForbidden {
		t.Fatalf("未启用平台建任务 code=%d，want 403", code)
	}
	if _, code := s.SetTenantPlatform(platformsAdminCtx(), "default", "gitea", true); code != http.StatusOK {
		t.Fatalf("enable gitea code=%d", code)
	}
	resp, code := s.CreateTaskDirect(ctx, domain.TaskKindRequirementCompliance,
		"gitea", "o", "r", "1", nil, false)
	if code != http.StatusOK || resp == nil || resp.TaskId == "" {
		t.Fatalf("启用后建任务失败：code=%d resp=%+v", code, resp)
	}
}
