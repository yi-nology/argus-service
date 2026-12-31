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

// TestBuild_TenantScopedAPIView API 调用方带租户声明时只得本租户仓库；
// 显式 WithoutScope（ticker）保留全租户聚合。
func TestBuild_TenantScopedAPIView(t *testing.T) {
	fs := &tenantFakeStore{
		repos: []learning.RepoRef{
			{Tenant: "tenant-a", Platform: "gitea", Owner: "acme", Repo: "app"},
			{Tenant: tenant.Default, Platform: "gitea", Owner: "acme", Repo: "app"},
		},
		rows: map[string][]learning.PatternState{
			"tenant-a|gitea/acme/app": {{Pattern: "ka", PatternText: "A", Plugin: "p", Posted: 7}},
			"default|gitea/acme/app":  {{Pattern: "kd", PatternText: "D", Plugin: "p", Posted: 2}},
		},
	}
	ctxA := tenant.NewContext(context.Background(), "tenant-a")
	rep, err := Build(ctxA, fs, Config{})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Repos) != 1 || rep.Repos[0].Tenant != "tenant-a" {
		t.Fatalf("API 租户视图应只含 tenant-a: %+v", rep.Repos)
	}
	repAll, err := Build(tenant.WithoutScope(context.Background()), fs, Config{})
	if err != nil {
		t.Fatal(err)
	}
	if len(repAll.Repos) != 2 {
		t.Fatalf("WithoutScope 应聚合全租户: %+v", repAll.Repos)
	}
	// default 租户声明同样只看 default（不得混入 tenant-a）。
	repDef, err := Build(tenant.NewContext(context.Background(), tenant.Default), fs, Config{})
	if err != nil {
		t.Fatal(err)
	}
	if len(repDef.Repos) != 1 || repDef.Repos[0].Tenant != tenant.Default {
		t.Fatalf("default 租户声明应只含 default: %+v", repDef.Repos)
	}
}

// TestBuild_GuidelineExcludesRegret 高 Posted + 高 Regret（自动误报史）不得进
// guidelines 建议（“无误报史”必须同时排除人工 suppress 与自动 regret）。
func TestBuild_GuidelineExcludesRegret(t *testing.T) {
	fs := &tenantFakeStore{
		repos: []learning.RepoRef{{Tenant: tenant.Default, Platform: "gitea", Owner: "acme", Repo: "app"}},
		rows: map[string][]learning.PatternState{
			"default|gitea/acme/app": {
				{Pattern: "k1", PatternText: "高 regret 模式", Plugin: "p", Posted: 5, Regret: 4},
			},
		},
	}
	rep, err := Build(context.Background(), fs, Config{Learning: learning.Config{Enabled: true, MinSamples: 3, SoftFloor: 0.35, HardFloor: 0.20}})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Repos) != 1 {
		t.Fatalf("repos=%d", len(rep.Repos))
	}
	if len(rep.Repos[0].Guideline) != 0 {
		t.Fatalf("高 Regret 模式不应进 guidelines: %+v", rep.Repos[0].Guideline)
	}
}
