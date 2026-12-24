// health_tenant_test.go —— #311 健康报告租户隔离回归：同坐标跨租户仓库的
// pattern 查询必须按行租户构造 ctx，报告区分租户且 default 输出零漂移。

package health

import (
	"context"
	"strings"
	"testing"

	"github.com/yi-nology/argus/internal/learning"
	"github.com/yi-nology/argus/internal/tenant"
)

// tenantFakeStore 模拟 storage 的真实行为：ListPatternRepos 跨租户带 Tenant 返回，
// ListRepoPatternStates 按 ctx 租户过滤。
type tenantFakeStore struct {
	repos []learning.RepoRef
	rows  map[string][]learning.PatternState
}

func (f *tenantFakeStore) ListPatternRepos(context.Context) ([]learning.RepoRef, error) {
	return f.repos, nil
}

func (f *tenantFakeStore) ListRepoPatternStates(ctx context.Context, platform, owner, repo string) ([]learning.PatternState, error) {
	return f.rows[tenant.FromContext(ctx)+"|"+platform+"/"+owner+"/"+repo], nil
}

func TestBuild_UsesRepoRefTenantForPatternQuery(t *testing.T) {
	fs := &tenantFakeStore{
		repos: []learning.RepoRef{
			{Tenant: "tenant-a", Platform: "gitea", Owner: "acme", Repo: "app"},
			{Tenant: tenant.Default, Platform: "gitea", Owner: "acme", Repo: "app"},
		},
		rows: map[string][]learning.PatternState{
			"tenant-a|gitea/acme/app": {
				{Pattern: "ka", PatternText: "租户 A 的模式", Plugin: "correctness", Posted: 7},
			},
			"default|gitea/acme/app": {
				{Pattern: "kd", PatternText: "默认租户的模式", Plugin: "correctness", Posted: 2},
			},
		},
	}
	rep, err := Build(context.Background(), fs, Config{
		Learning: learning.Config{Enabled: true, MinSamples: 3, SoftFloor: 0.35, HardFloor: 0.20},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Repos) != 2 {
		t.Fatalf("应 2 个仓库（同坐标跨租户）: %+v", rep.Repos)
	}
	byTenant := map[string]RepoHealth{}
	for _, rh := range rep.Repos {
		byTenant[rh.Tenant] = rh
	}
	if got := byTenant["tenant-a"]; got.Posted != 7 || got.Patterns != 1 {
		t.Fatalf("tenant-a 应查到自己的 pattern 行（posted=7）: %+v", got)
	}
	if got := byTenant[tenant.Default]; got.Posted != 2 || got.Patterns != 1 {
		t.Fatalf("default 应查到自己的 pattern 行（posted=2）: %+v", got)
	}

	out := Render(rep, learning.Config{})
	if !strings.Contains(out, "**[tenant-a] gitea/acme/app**") {
		t.Fatalf("非 default 租户应有 [tenant-a] 前缀:\n%s", out)
	}
	if strings.Contains(out, "[default] ") {
		t.Fatalf("default 租户不应带前缀（输出零漂移）:\n%s", out)
	}
	if !strings.Contains(out, "**gitea/acme/app**") {
		t.Fatalf("default 租户仓库行应原样渲染:\n%s", out)
	}
}
