package bootstrap

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"github.com/oekit/logx"
	"github.com/yi-nology/go-git-platform/model"
	"github.com/yi-nology/go-git-platform/provider"

	"github.com/yi-nology/argus/internal/config"
	"github.com/yi-nology/argus/internal/pollertask"
)

// hookFake 只实现 WebhookManager 三方法（EnsureWebhook 的消费面）；未覆盖方法借
// 嵌入接口 panic 兜底。
type hookFake struct {
	provider.Provider
	// mu：ensureWebhooksTenant 并发（上界 4）下多仓可能并发触达同一 provider
	// 打桩——写面加锁防 -race；读面（existing）构造后不再写。
	mu         sync.Mutex
	existing   []*model.PlatformWebhook
	created    provider.CreateWebhookOptions
	createN    int
	patched    *provider.UpdateWebhookOptions
	updateN    int
	nextHookID int64
	updateErr  error // 非 nil 时 UpdateWebhook 返之（conflict 透传用）
}

func (f *hookFake) ListWebhooks(_ context.Context, _, _ string) ([]*model.PlatformWebhook, error) {
	return f.existing, nil
}

func (f *hookFake) CreateWebhook(_ context.Context, opts provider.CreateWebhookOptions) (*model.PlatformWebhook, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.createN++
	f.created = opts
	f.nextHookID++
	return &model.PlatformWebhook{ID: f.nextHookID, URL: opts.URL}, nil
}

func (f *hookFake) GetWebhook(_ context.Context, _, _ string, _ int64) (*model.PlatformWebhook, error) {
	return &model.PlatformWebhook{ID: 1}, nil
}

func (f *hookFake) UpdateWebhook(_ context.Context, _, _ string, _ int64, opts provider.UpdateWebhookOptions) (*model.PlatformWebhook, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.updateN++
	f.patched = &opts
	if f.updateErr != nil {
		return nil, f.updateErr
	}
	return &model.PlatformWebhook{ID: 1}, nil
}

// TestEnsureWebhooksCreatesWithSecret 无既有钩子 → EnsureCreated，secret 随建
// 生效不补写（gp#34 EnsureSecretAlwaysUpdate 语义：仅 match 分支重写，v5.5.1 收编）。
func TestEnsureWebhooksCreatesAndPatchesSecret(t *testing.T) {
	f := &hookFake{}
	cfg := &config.Config{
		PublicURL: "http://argus:8899",
		Platforms: map[string]config.PlatformConfig{
			"gitea": {Token: "t", Secret: "s1"},
		},
	}
	targets := []pollertask.Target{{Platform: "gitea", Owner: "o", Repo: "r"}}
	ensureWebhooksTenant(context.Background(), stubSDK{"gitea": f}, cfg, logx.Nop(), targets, nil)

	if f.createN != 1 {
		t.Fatalf("应创建 1 次，got %d", f.createN)
	}
	if f.created.URL != "http://argus:8899/webhook/gitea" {
		t.Fatalf("回调 URL 错: %q", f.created.URL)
	}
	if len(f.created.Events) != 2 || f.created.Events[0] != "pull_request_only" || f.created.Events[1] != "issue_comment" {
		t.Fatalf("gitea 默认事件词表错: %v", f.created.Events)
	}
	if f.updateN != 0 {
		t.Fatalf("created 分支不应补写（secret 随建生效）: updateN=%d", f.updateN)
	}
}

// TestEnsureWebhooksMatchRotatesSecret URL+事件集匹配 → AlwaysUpdate 重写 secret
// （轮换收敛进单次 ensure 往返，替代 v5.4.1 时代的后置补写 workaround）。
func TestEnsureWebhooksMatchRotatesSecret(t *testing.T) {
	f := &hookFake{existing: []*model.PlatformWebhook{
		{ID: 7, URL: "http://argus:8899/webhook/gitea", Events: []string{"pull_request_only", "issue_comment"}},
	}}
	cfg := &config.Config{
		PublicURL: "http://argus:8899",
		Platforms: map[string]config.PlatformConfig{
			"gitea": {Token: "t", Secret: "rotated"},
		},
	}
	targets := []pollertask.Target{{Platform: "gitea", Owner: "o", Repo: "r"}}
	ensureWebhooksTenant(context.Background(), stubSDK{"gitea": f}, cfg, logx.Nop(), targets, nil)

	if f.createN != 0 {
		t.Fatalf("match 不应新建: createN=%d", f.createN)
	}
	if f.updateN != 1 || f.patched == nil || f.patched.Secret == nil || *f.patched.Secret != "rotated" {
		t.Fatalf("match 应重写 secret（EnsureSecretAlwaysUpdate）: updateN=%d patched=%v", f.updateN, f.patched)
	}
}

// TestEnsureWebhooksConflictNotFailed v0.137 红利：Ensure 409（OutcomeConflict
// 唯一 outcome+err 分支）=并发修改非故障——消费面单独计 conflict 不计 failed
// （IsConflict 判别，上游 ensureWebhookSecret patch secret 路径透传）。
func TestEnsureWebhooksConflictNotFailed(t *testing.T) {
	f := &hookFake{
		existing: []*model.PlatformWebhook{
			{ID: 7, URL: "http://argus:8899/webhook/gitea", Events: []string{"pull_request_only", "issue_comment"}},
		},
		updateErr: fmt.Errorf("webhook concurrently modified: %w", provider.ErrConflict),
	}
	cfg := &config.Config{
		PublicURL: "http://argus:8899",
		Platforms: map[string]config.PlatformConfig{
			"gitea": {Token: "t", Secret: "s1"},
		},
	}
	targets := []pollertask.Target{{Platform: "gitea", Owner: "o", Repo: "r"}}
	sum := ensureWebhooksTenant(context.Background(), stubSDK{"gitea": f}, cfg, logx.Nop(), targets, nil)

	if f.createN != 0 || f.updateN != 1 {
		t.Fatalf("conflict 应走 patch 路径且零新建: create=%d update=%d", f.createN, f.updateN)
	}
	if sum.conflict != 1 {
		t.Fatalf("conflict 计数 = %d, want 1", sum.conflict)
	}
	if sum.failed != 0 {
		t.Fatalf("409 并发修改不应计 failed（非故障）: failed=%d", sum.failed)
	}
}

// TestEnsureWebhooksSkipsNoSecret 缺 secret：入站 fail-closed 全拒，建了也白建 →
// 跳过且零 API 调用。
func TestEnsureWebhooksSkipsNoSecret(t *testing.T) {
	f := &hookFake{}
	cfg := &config.Config{
		PublicURL: "http://argus:8899",
		Platforms: map[string]config.PlatformConfig{
			"gitea": {Token: "t"},
		},
	}
	ensureWebhooksTenant(context.Background(), stubSDK{"gitea": f}, cfg, logx.Nop(),
		[]pollertask.Target{{Platform: "gitea", Owner: "o", Repo: "r"}}, nil)
	if f.createN != 0 || f.updateN != 0 {
		t.Fatalf("缺 secret 应跳过，got create=%d update=%d", f.createN, f.updateN)
	}
}

// TestEventsForOverride 显式覆盖优先于内置默认。
func TestEventsForOverride(t *testing.T) {
	pc := config.PlatformConfig{WebhookEvents: " pull_request_only , issue_comment , push "}
	got := eventsFor(pc, "gitea")
	if len(got) != 3 || got[2] != "push" {
		t.Fatalf("覆盖词表解析错: %v", got)
	}
	if eventsFor(config.PlatformConfig{}, "unknown-platform") != nil {
		t.Fatal("无默认词表且无覆盖应返回 nil（调用方跳过）")
	}
}

// stubSDK webhookSDK 打桩。
type stubSDK map[string]provider.Provider

func (s stubSDK) Provider(platform string) (provider.Provider, error) {
	if p, ok := s[platform]; ok {
		return p, nil
	}
	return nil, context.Canceled
}

// TestGitlabEventsIncludeNote 钉 GitLab 事件词表含 note（评论）事件——上游
// go-git-platform v0.101.1（#32）修复后 SDK 面可表达；词表漏掉它 = GitLab
// 评论命令链路静默不通（ensure 建出的钩子收不到评论）。
func TestGitlabEventsIncludeNote(t *testing.T) {
	evs := eventsFor(config.PlatformConfig{}, "gitlab")
	found := false
	for _, e := range evs {
		if e == "note" {
			found = true
		}
	}
	if !found {
		t.Fatalf("gitlab 默认词表缺 note 事件: %v", evs)
	}
}

// TestWebhookEventsCoverSupportedPlatforms 事件词表完备性：config.SupportedPlatforms
// 每个平台必须有内置默认词表——缺条目时 eventsFor 返回 nil，该平台 webhook ensure
// 静默跳过（自动注册失效），曾使 forgejo 成为死条目（词表有、config 装载无）。
func TestWebhookEventsCoverSupportedPlatforms(t *testing.T) {
	for _, p := range config.SupportedPlatforms {
		if evs, ok := webhookEvents[p]; !ok || len(evs) == 0 {
			t.Fatalf("webhookEvents 缺平台 %q 的默认词表（config.SupportedPlatforms 有）", p)
		}
	}
}
