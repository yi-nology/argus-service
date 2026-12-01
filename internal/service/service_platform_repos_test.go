// service_platform_repos_test.go —— 平台仓库发现面测试（v9.3.0 关联批）：
// 授权门 / 平台词表门 / List 全链（fake provider：去重+投影+排序）/
// Register 写面（tenant_repos 登记 + 租户归属）。

package service

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/yi-nology/go-git-platform/model"
	"github.com/yi-nology/go-git-platform/provider"

	"github.com/yi-nology/argus/internal/argusctx"
	"github.com/yi-nology/argus/internal/config"
	"github.com/yi-nology/argus/internal/storage"
)

// reposFakePR 打桩平台：ListRepos 供发现面；其余借嵌入接口（不应触达）。
type reposFakePR struct {
	provider.Provider
	repos map[int][]*model.PlatformRepo
	calls map[int]int
}

func (f *reposFakePR) ListRepos(_ context.Context, opts provider.ListRepoOptions) ([]*model.PlatformRepo, error) {
	f.calls[opts.Page]++
	return f.repos[opts.Page], nil
}

func TestPlatformReposGates(t *testing.T) {
	plat := &reposFakePR{repos: map[int][]*model.PlatformRepo{}, calls: map[int]int{}}
	s := &Service{Cfg: &config.Config{}, SDK: argusctx.NewSDKCtxStubbed(nil, map[string]provider.Provider{"gitlab": plat})}
	ctx := ContextWithSession(ContextWithScope(context.Background(), "admin"), "root", storage.RoleAdmin)

	// 未知平台 → 400。
	if _, status := s.ListPlatformRepos(ctx, "nope"); status != 400 {
		t.Fatalf("未知平台 status=%d, want 400", status)
	}
	// 未装配平台 → 404。
	if _, status := s.ListPlatformRepos(ctx, "gitea"); status != 404 {
		t.Fatalf("未装配平台 status=%d, want 404", status)
	}
}

func TestPlatformReposList(t *testing.T) {
	plat := &reposFakePR{
		repos: map[int][]*model.PlatformRepo{
			1: {
				{Platform: "gitlab", Owner: "obs", Name: "tools", FullName: "obs/tools", Description: "d1", DefaultBranch: "main", Private: true},
				{Platform: "gitlab", Owner: "obs", Name: "tools", FullName: "obs/tools", Description: "dup"},
				{Platform: "gitlab", Owner: "obs", Name: "deploy-kit", FullName: "obs/deploy-kit"},
			},
			2: {
				{Platform: "gitlab", Owner: "obs", Name: "aa-first", FullName: "obs/aa-first"},
				// 第 2 页不满 100 条即停页（下面断言 calls[2]==1）。
				{Platform: "gitlab", Owner: "x", Name: "y"},
			},
		},
		calls: map[int]int{},
	}
	s := &Service{Cfg: &config.Config{}, SDK: argusctx.NewSDKCtxStubbed(nil, map[string]provider.Provider{"gitlab": plat})}
	svc := ContextWithSession(ContextWithScope(context.Background(), "admin"), "root", storage.RoleAdmin)

	data, status := s.ListPlatformRepos(svc, "GitLab")
	if status != 200 {
		t.Fatalf("status=%d, want 200", status)
	}
	repos := data["repos"].([]PlatformRepoView)
	// 第 1 页 3 条（同坐标重复 1 条）< 100 ⇒ 停页：去重后 2 条，第 2 页不调。
	if len(repos) != 2 {
		t.Fatalf("repos=%d (want 2：同坐标去重 1 条)，got %+v", len(repos), repos)
	}
	if repos[0].Repo != "deploy-kit" || repos[1].Repo != "tools" {
		t.Fatalf("排序异常：%+v", repos)
	}
	if repos[1].Private != true || repos[1].DefaultBranch != "main" || repos[1].Description != "d1" {
		t.Fatalf("投影面异常：%+v", repos[1])
	}
	if plat.calls[1] != 1 || plat.calls[2] != 0 {
		t.Fatalf("分页调用异常：p1=%d p2=%d（第 1 页不满即停）", plat.calls[1], plat.calls[2])
	}
}

func TestPlatformReposRegister(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "pr.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	s := &Service{Cfg: &config.Config{}, Store: st}
	ctx := ContextWithSession(ContextWithScope(context.Background(), "admin"), "root", storage.RoleAdmin)

	data, status := s.RegisterPlatformRepos(ctx, RegisterReposInput{
		Platform: "gitlab",
		Repos: []PlatformRepoRef{
			{Owner: "obs", Repo: "tools"},
			{Owner: "obs", Repo: "deploy-kit"},
			{Owner: "", Repo: "空坐标跳过"},
		},
	})
	if status != 200 {
		t.Fatalf("status=%d", status)
	}
	if got := data["registered"].(int); got != 2 {
		t.Fatalf("registered=%d, want 2", got)
	}
	if _, ok := st.ResolveTenantRepo(ctx, "gitlab", "obs", "tools"); !ok {
		t.Fatal("tools 未登记进 tenant_repos 路由表")
	}
	if _, ok := st.ResolveTenantRepo(ctx, "gitlab", "obs", "deploy-kit"); !ok {
		t.Fatal("deploy-kit 未登记")
	}
	// 空坐标不计、未知平台拒载。
	if _, status := s.RegisterPlatformRepos(ctx, RegisterReposInput{Platform: "nope", Repos: []PlatformRepoRef{{Owner: "a", Repo: "b"}}}); status != 400 {
		t.Fatalf("未知平台 status=%d, want 400", status)
	}
}
