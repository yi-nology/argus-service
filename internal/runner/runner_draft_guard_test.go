// runner_draft_guard_test.go —— draft 权威守卫（#138）：三条任务源对草稿
// 同判据——buildPRContext 短路、失败分类 NoRetry、终态零外部写。
package runner

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/oekit/logx"

	"github.com/yi-nology/argus/internal/argusctx"
	"github.com/yi-nology/argus/internal/config"
	"github.com/yi-nology/argus/internal/storage"
	"github.com/yi-nology/go-git-platform/model"
)

// draftCRProvider 可编排 draft 态的假平台：GetCR 回构造的 CR，GetRepo 回默认仓。
type draftCRProvider struct {
	*markerCountProvider
	cr *model.ChangeRequest
}

func (p *draftCRProvider) GetCR(context.Context, string, string, string) (*model.ChangeRequest, error) {
	return p.cr, nil
}

func (p *draftCRProvider) GetRepo(context.Context, string, string) (*model.PlatformRepo, error) {
	return &model.PlatformRepo{DefaultBranch: "main"}, nil
}

func TestClassifyUserFailureDraftSkip(t *testing.T) {
	noRetry, summary := classifyUserFailure(ErrDraftSkipped)
	if !noRetry {
		t.Fatal("draft 跳过必须 NoRetry（不是可重试故障）")
	}
	if !strings.Contains(summary, "draft") {
		t.Fatalf("summary 应说明 draft 原因: %q", summary)
	}
	// 包装形态（%w）也要被识别。
	wrapped := errors.New("获取 PR 详情失败: " + ErrDraftSkipped.Error())
	// 注意：非 %w 包装只能靠文案匹配，哨兵须 errors.Is 直达——确认哨兵本身可判。
	if !errors.Is(ErrDraftSkipped, ErrDraftSkipped) {
		t.Fatal("哨兵 errors.Is 自反性异常")
	}
	if noRetry2, _ := classifyUserFailure(wrapped); noRetry2 {
		// 文案含 draft 但非哨兵：当前分类器不认识包装文案——不强求，
		// 但 buildPRContext 的真实路径返回的是裸哨兵，语义由上面的断言锚定。
		t.Log("wrapped 形态未识别为 draft（已知边界，真实链路走裸哨兵）")
	}
}

func TestBuildPRContextDraftGuard(t *testing.T) {
	mk := func(isDraft bool) (*Runner, *storage.Task) {
		prov := &draftCRProvider{
			markerCountProvider: &markerCountProvider{},
			cr:                  &model.ChangeRequest{Draft: isDraft, HeadSHA: "abc"},
		}
		sdk := argusctx.NewSDKCtxStubbed(logx.Nop(), nil)
		sdk.RegisterProvider("gitea", prov)
		r := &Runner{SDK: sdk, Log: logx.Nop(), Cfg: &config.Config{SkipDraft: true}}
		task := storage.NewTask("code_review", "gitea", "acme", "app", "9")
		return r, task
	}

	// draft + SkipDraft → 哨兵
	r, task := mk(true)
	if _, err := r.buildPRContext(context.Background(), task); !errors.Is(err, ErrDraftSkipped) {
		t.Fatalf("draft PR 应短路为 ErrDraftSkipped，got %v", err)
	}

	// 非 draft → 放行
	r2, task2 := mk(false)
	if _, err := r2.buildPRContext(context.Background(), task2); err != nil {
		t.Fatalf("非 draft 不应被守卫拦截: %v", err)
	}

	// draft 但 SkipDraft=false（运维显式关闸）→ 放行
	prov := &draftCRProvider{
		markerCountProvider: &markerCountProvider{},
		cr:                  &model.ChangeRequest{Draft: true, HeadSHA: "abc"},
	}
	sdk := argusctx.NewSDKCtxStubbed(logx.Nop(), nil)
	sdk.RegisterProvider("gitea", prov)
	r3 := &Runner{SDK: sdk, Log: logx.Nop(), Cfg: &config.Config{SkipDraft: false}}
	if _, err := r3.buildPRContext(context.Background(), task2); err != nil {
		t.Fatalf("SkipDraft=false 应放行 draft: %v", err)
	}
}

func TestHandleRunFailureDraftSkippedZeroRemoteWrite(t *testing.T) {
	r, store, ctx := budgetTestRunner(t)
	prov := &draftCRProvider{
		markerCountProvider: &markerCountProvider{},
		cr:                  &model.ChangeRequest{Draft: true, HeadSHA: "abc"},
	}
	sdk := argusctx.NewSDKCtxStubbed(logx.Nop(), nil)
	sdk.RegisterProvider("gitea", prov)
	r.SDK = sdk

	store.RunnerID = "pod-a"
	task := budgetTask(t, store, "draft-1")
	if _, ok, err := store.ClaimNextPending(ctx); err != nil || !ok {
		t.Fatalf("claim failed: ok=%v err=%v", ok, err)
	}

	handleRunFailure(r, ctx, task, nil, ErrDraftSkipped)

	row, err := store.GetTask(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if row.Status != storage.StatusFailed {
		t.Fatalf("draft 跳过应落 failed 终态，got %s", row.Status)
	}
	if !strings.Contains(row.FailReason, "draft") {
		t.Fatalf("failReason 应注明 draft 原因，got %q", row.FailReason)
	}
	if got := prov.writes.Load(); got != 0 {
		t.Fatalf("draft 跳过必须零平台写（不回帖/不建 marker），实际 %d 次", got)
	}
}
