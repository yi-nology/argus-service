package bootstrap

// ensureWebhooks 的跳过/失败分支：平台不可用、缺 token、事件词表缺失、
// 非冲突失败都必须计数并继续处理后续仓库（不因单仓失败中断整轮）。

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/oekit/logx"
	"github.com/yi-nology/go-git-platform/model"
	"github.com/yi-nology/go-git-platform/provider"

	"github.com/yi-nology/argus/internal/config"
	"github.com/yi-nology/argus/internal/pollertask"
)

func TestEnsureWebhooksSkipsAndFailsBranches(t *testing.T) {
	cfg := &config.Config{
		PublicURL: "http://argus:8899",
		Platforms: map[string]config.PlatformConfig{
			// 缺 token：跳过
			"gitea": {Secret: "s"},
			// token/secret 齐但无默认事件词表：跳过
			"custom": {Token: "t", Secret: "s"},
		},
	}
	targets := []pollertask.Target{
		{Platform: "missing-platform", Owner: "o", Repo: "r"}, // provider 不可用
		{Platform: "gitea", Owner: "o", Repo: "r"},            // 缺 token
		{Platform: "custom", Owner: "o", Repo: "r"},           // 无事件词表
	}
	gitea, custom := &hookFake{}, &hookFake{}
	sum := ensureWebhooksTenant(context.Background(),
		stubSDK{"gitea": gitea, "custom": custom}, cfg, logx.Nop(), targets, nil)
	if sum.failed != 1 {
		t.Errorf("平台不可用 failed = %d, want 1", sum.failed)
	}
	if gitea.createN != 0 || custom.createN != 0 {
		t.Errorf("缺 token/词表分支不应发起创建: gitea=%d custom=%d", gitea.createN, custom.createN)
	}
	if sum.created != 0 || sum.updated != 0 || sum.unchanged != 0 || sum.conflict != 0 {
		t.Errorf("跳过分支不应产生动作: %+v", sum)
	}
}

func TestEnsureWebhooksNonConflictFailureCounted(t *testing.T) {
	f := &hookFake{
		existing: []*model.PlatformWebhook{
			{ID: 7, URL: "http://argus:8899/webhook/gitea",
				Events: []string{"pull_request_only", "issue_comment"}},
		},
		updateErr: errors.New("platform 500"),
	}
	cfg := &config.Config{
		PublicURL: "http://argus:8899",
		Platforms: map[string]config.PlatformConfig{"gitea": {Token: "t", Secret: "s"}},
	}
	sum := ensureWebhooksTenant(context.Background(), stubSDK{"gitea": f}, cfg, logx.Nop(),
		[]pollertask.Target{{Platform: "gitea", Owner: "o", Repo: "r"}}, nil)
	if sum.failed != 1 || sum.conflict != 0 {
		t.Fatalf("非冲突失败应计 failed 不计 conflict: %+v", sum)
	}
	if f.updateN != 1 {
		t.Fatalf("应尝试 secret patch 一次, got %d", f.updateN)
	}
}

func TestEnsureWebhooksContinuesAfterFailure(t *testing.T) {
	// 第一仓失败不阻断第二仓：两个平台各自独立处理。
	f := &hookFake{updateErr: errors.New("boom"),
		existing: []*model.PlatformWebhook{
			{ID: 1, URL: "http://argus:8899/webhook/gitea",
				Events: []string{"pull_request_only", "issue_comment"}},
		}}
	okFake := &hookFake{}
	cfg := &config.Config{
		PublicURL: "http://argus:8899",
		Platforms: map[string]config.PlatformConfig{
			"gitea":  {Token: "t", Secret: "s"},
			"github": {Token: "t", Secret: "s"},
		},
	}
	sum := ensureWebhooksTenant(context.Background(), stubSDK{"gitea": f, "github": okFake},
		cfg, logx.Nop(), []pollertask.Target{
			{Platform: "gitea", Owner: "o", Repo: "r1"},
			{Platform: "github", Owner: "o", Repo: "r2"},
		}, nil)
	if sum.failed != 1 || sum.created != 1 {
		t.Fatalf("失败后应继续创建下一仓: %+v", sum)
	}
	if okFake.createN != 1 {
		t.Errorf("github 应创建 1 次, got %d", okFake.createN)
	}
}

// TestEnsureWebhooksTenantDestinationMapped 映射仓单跑：租户基址+密钥。
func TestEnsureWebhooksTenantDestinationMapped(t *testing.T) {
	cfg := tenantDestCfg()
	resolve := tenantDestResolver(cfg)
	f := &hookFake{}
	ensureWebhooksTenant(context.Background(), stubSDK{"gitea": f}, cfg, logx.Nop(),
		[]pollertask.Target{{Platform: "gitea", Owner: "mapped", Repo: "r"}}, resolve)
	if f.created.URL != "http://tenant-a-hook:8899/webhook/gitea" || f.created.Secret != "tenant-sec" {
		t.Fatalf("映射仓应用租户基址+密钥: %+v", f.created)
	}
}

// TestEnsureWebhooksTenantDestinationPlain 未映射仓单跑：回落全局。
func TestEnsureWebhooksTenantDestinationPlain(t *testing.T) {
	cfg := tenantDestCfg()
	resolve := tenantDestResolver(cfg)
	f := &hookFake{}
	ensureWebhooksTenant(context.Background(), stubSDK{"gitea": f}, cfg, logx.Nop(),
		[]pollertask.Target{{Platform: "gitea", Owner: "plain", Repo: "r"}}, resolve)
	if f.created.URL != "http://global:8899/webhook/gitea" || f.created.Secret != "global-sec" {
		t.Fatalf("未映射仓应回落全局: %+v", f.created)
	}
}

func tenantDestCfg() *config.Config {
	return &config.Config{
		PublicURL: "http://global:8899",
		Platforms: map[string]config.PlatformConfig{
			"gitea": {Token: "t", Secret: "global-sec"},
		},
		TenantProfiles: map[string]config.TenantProfile{
			"tenant-a": {
				WebhookBaseURL: "http://tenant-a-hook:8899",
				Platforms:      map[string]config.PlatformConfig{"gitea": {Secret: "tenant-sec"}},
			},
		},
	}
}

func tenantDestResolver(cfg *config.Config) tenantProfileResolve {
	return func(platform, owner, repo string) (config.TenantProfile, string, bool) {
		if owner == "mapped" {
			return cfg.TenantProfiles["tenant-a"], "tenant-a", true
		}
		return config.TenantProfile{}, "", false
	}
}

// routeSplitFake 的 owner 路由：EnsureWebhook 把 owner/repo 存在 opts 里，
// List/Create 签名不带 owner——用 Ensure 调用序不可能按仓分派 fake。改用
// 单 fake 顺序捕获两次创建（mapped 先 plain 后——targets 顺序保证）。

func TestWebhookEnsureFailureHint(t *testing.T) {
	moved := &provider.ProviderError{Op: "UpdateWebhook", StatusCode: 405,
		Cause: errors.New("Non GET methods are not allowed for moved projects")}
	if hint := webhookEnsureFailureHint(moved); !strings.Contains(hint, "迁移") || !strings.Contains(hint, "ARGUS_POLL_REPOS") {
		t.Fatalf("moved project hint 不准确: %q", hint)
	}
	if hint := webhookEnsureFailureHint(fmt.Errorf("wrap: %w", provider.ErrNotFound)); !strings.Contains(hint, "移除") {
		t.Fatalf("gone hint 不准确: %q", hint)
	}
	if hint := webhookEnsureFailureHint(errors.New("platform 500")); hint != "poller 兜底不受影响" {
		t.Fatalf("generic hint = %q", hint)
	}
}
