package runner

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/oekit/logx"
	"github.com/yi-nology/go-git-platform/model"
	"github.com/yi-nology/go-git-platform/provider"

	"github.com/yi-nology/argus/internal/argusctx"
	"github.com/yi-nology/argus/internal/storage"
)

type markerCountProvider struct {
	provider.Provider
	writes atomic.Int32
}

func (m *markerCountProvider) ListIssueComments(context.Context, string, string, string) ([]*model.IssueComment, error) {
	return nil, nil
}
func (m *markerCountProvider) CreateIssueComment(context.Context, string, string, string, string) (*model.IssueComment, error) {
	m.writes.Add(1)
	return &model.IssueComment{ID: 1}, nil
}
func (m *markerCountProvider) UpdateIssueComment(context.Context, string, string, string, int64, string) (*model.IssueComment, error) {
	m.writes.Add(1)
	return &model.IssueComment{ID: 1}, nil
}

func TestClassifyUserFailure(t *testing.T) {
	cases := []struct {
		name     string
		errText  string
		noRetry  bool
		contains string
	}{
		{"401令牌无效", "POST /api/v1/repos: 401 Bad credentials", true, "令牌"},
		{"403无权", "403 Forbidden: resource not accessible", true, "权限"},
		{"404不存在", "404 Not Found: repo gone", true, "不存在"},
		{"仓库已迁移", "gitlab UpdateWebhook: HTTP 405: 405 {message: Non GET methods are not allowed for moved projects}", true, "改名或迁移"},
		{"429限流", "429 Too Many Requests rate limit exceeded", false, "限流"},
		{"超时", "context deadline exceeded", false, "超时"},
		{"凭据脱敏", "dial failed Authorization: Bearer sk-secret-99999999", false, ""},
		// 2026-12-05 审计：裸 "not found" 不再判永久失败（LLM/插件文案常含它，
		// 误判会让一次瞬时/配置错误永久 NoRetry 且文案指向仓库不存在）。
		{"模型不存在可重试", "openai: model not found: qwen-x", false, ""},
		{"插件命令不存在可重试", "exec: \"ocr\": command not found", false, ""},
	}
	for _, c := range cases {
		noRetry, summary := classifyUserFailure(errors.New(c.errText))
		if noRetry != c.noRetry {
			t.Errorf("%s: noRetry=%v want %v", c.name, noRetry, c.noRetry)
		}
		if c.contains != "" && !strings.Contains(summary, c.contains) {
			t.Errorf("%s: summary=%q missing %q", c.name, summary, c.contains)
		}
		if strings.Contains(summary, "sk-secret-99999999") {
			t.Errorf("%s: summary leaked secret: %q", c.name, summary)
		}
	}
	// 类型化哨兵优先于文案：SDK 的 ErrNotFound 即使文案无 "404" 也判永久失败。
	if noRetry, summary := classifyUserFailure(fmt.Errorf("sdk: %w", provider.ErrNotFound)); !noRetry ||
		!strings.Contains(summary, "不存在") {
		t.Errorf("provider.ErrNotFound 应判永久失败: noRetry=%v summary=%q", noRetry, summary)
	}
}

// TestFencedWorkerDoesNotOverwritePRMarker 验证归属易主（fenced=true）后，
// 僵尸 Worker 的失败/预算拒绝均不得改写 PR 评论。
func TestFencedWorkerDoesNotOverwritePRMarker(t *testing.T) {
	r, store, ctx := budgetTestRunner(t)
	mp := &markerCountProvider{}
	sdk := argusctx.NewSDKCtxStubbed(logx.Nop(), nil)
	sdk.RegisterProvider("gitea", mp)
	r.SDK = sdk

	// 进程 A 领取任务
	store.RunnerID = "pod-a"
	task := budgetTask(t, store, "fenced-1")
	if _, ok, err := store.ClaimNextPending(ctx); err != nil || !ok {
		t.Fatalf("claim failed: ok=%v err=%v", ok, err)
	}
	// 模拟被进程 B 接管（runner_id 已变更为 pod-b）
	store.RunnerID = "pod-b"
	if _, err := store.ResetRunningToPending(ctx, 0); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := store.ClaimNextPending(ctx); err != nil || !ok {
		t.Fatalf("reclaim failed: ok=%v err=%v", ok, err)
	}

	// 切回进程 A 身份触发失败收口与预算拒绝 → 两者均应 fenced 且零写 PR 评论
	store.RunnerID = "pod-a"
	r.handleRunFailure(ctx, task, nil, errors.New("401 unauthorized"))
	r.rejectByBudget(ctx, task, "预算已耗尽", "下月重试")

	if got := mp.writes.Load(); got != 0 {
		t.Fatalf("fenced 僵尸 Worker 不得更新 PR 评论，实际写调用=%d", got)
	}
}

// TestRejectByBudgetNoRetry 验证预算耗尽落 failed 且 next_retry_at=nil（不自动重试）。
func TestRejectByBudgetNoRetry(t *testing.T) {
	r, store, ctx := budgetTestRunner(t)
	store.RunnerID = "pod-a"
	task := budgetTask(t, store, "budget-noretry-1")
	if _, ok, err := store.ClaimNextPending(ctx); err != nil || !ok {
		t.Fatalf("claim failed: ok=%v err=%v", ok, err)
	}
	r.rejectByBudget(ctx, task, "月度预算耗尽", "下月重试")
	got, err := store.GetTask(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != storage.StatusFailed || got.NextRetryAt != nil {
		t.Fatalf("预算超限必须落 failed 且不排期重试: status=%s next=%v", got.Status, got.NextRetryAt)
	}
}
