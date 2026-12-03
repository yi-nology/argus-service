package runner

import (
	"context"
	"testing"

	"github.com/oekit/logx"

	"github.com/yi-nology/argus/internal/argusctx"
	"github.com/yi-nology/argus/internal/domain"
	"github.com/yi-nology/argus/internal/storage"
)

// TestSetStartMarkerDryRunZeroWrites 验证 DryRun、DiffPreview 与无 PR 号场景
// 均严格零写外部代码托管平台（杜绝在真实 PR 上残留“🔍 审查中”僵尸评论）。
func TestSetStartMarkerDryRunZeroWrites(t *testing.T) {
	mp := &markerCountProvider{}
	sdk := argusctx.NewSDKCtxStubbed(logx.Nop(), nil)
	sdk.RegisterProvider("gitea", mp)
	r := &Runner{SDK: sdk, Log: logx.Nop()}
	ctx := context.Background()

	cases := []*storage.Task{
		{ID: "dr-1", Kind: domain.TaskKindCodeReview, Platform: "gitea", Owner: "o", Repo: "r", Number: "1", DryRun: true},
		{ID: "dr-2", Kind: domain.TaskKindDiffPreview, Platform: "gitea", Owner: "o", Repo: "r", Number: "1"},
		{ID: "dr-3", Kind: domain.TaskKindCIAnalysis, Platform: "gitea", Owner: "o", Repo: "r", Number: ""},
	}
	for _, task := range cases {
		r.postStartMarker(ctx, task)
		r.setStartMarker(ctx, task, "stage update")
	}
	if got := mp.writes.Load(); got != 0 {
		t.Fatalf("DryRun/DiffPreview/空PR号必须零平台写，实际写调用=%d", got)
	}
}
