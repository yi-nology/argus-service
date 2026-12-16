package runner

import (
	"context"
	"strings"
	"testing"

	"github.com/oekit/logx"

	"github.com/yi-nology/argus/internal/argusctx"
	"github.com/yi-nology/argus/internal/config"
	"github.com/yi-nology/argus/internal/plugin"
	"github.com/yi-nology/argus/internal/reportmode"
	"github.com/yi-nology/argus/internal/storage"
	"github.com/yi-nology/go-git-platform/model"
)

// #217 状态元数据从平台 CR 映射进 PRContext（SkipDraft=false 时草稿放行并标 Draft）。
func TestBuildPRContextStateMetadata(t *testing.T) {
	prov := &draftCRProvider{
		markerCountProvider: &markerCountProvider{},
		cr: &model.ChangeRequest{
			State: model.CRStateMerged, MergeStatus: "conflicting",
			Draft: true, HeadSHA: "abc", SourceBranch: "feat", TargetBranch: "main",
		},
	}
	sdk := argusctx.NewSDKCtxStubbed(logx.Nop(), nil)
	sdk.RegisterProvider("gitea", prov)
	r := &Runner{SDK: sdk, Log: logx.Nop(), Cfg: &config.Config{SkipDraft: false}}
	task := storage.NewTask("code_review", "gitea", "acme", "app", "10")
	pr, err := r.buildPRContext(context.Background(), task)
	if err != nil {
		t.Fatalf("buildPRContext: %v", err)
	}
	if pr.State != string(model.CRStateMerged) || pr.MergeStatus != "conflicting" || !pr.Draft {
		t.Fatalf("状态映射缺失: state=%q merge=%q draft=%v", pr.State, pr.MergeStatus, pr.Draft)
	}
}

// #217 决策简报：非普通态标注可见，opened 普通态头行零漂移。
func TestDecisionReportPRState(t *testing.T) {
	r := &Runner{Cfg: &config.Config{}}
	out := func(pr *plugin.PRContext) string {
		return r.buildDecisionReport(testCtx(), storageTaskStub(), pr,
			&plugin.WorkflowOutput{Verdict: "approve"}, taskKnobs{reportMode: reportmode.Both})
	}
	normal := prContextStub()
	normal.State, normal.MergeStatus = "opened", "mergeable"
	got := out(normal)
	if strings.Contains(got, "｜状态：") || strings.Contains(got, "合并状态：") {
		t.Fatalf("opened 普通态不应出现状态标注:\n%s", got)
	}
	if !strings.Contains(got, "结论：**Go**｜流水线：") {
		t.Fatalf("普通态头行发生漂移:\n%s", got)
	}

	merged := prContextStub()
	merged.State, merged.MergeStatus = "merged", "conflicting"
	got = out(merged)
	for _, want := range []string{
		"｜状态：已合并（事后评审）｜意见：",
		"> ⚠️ 合并状态：存在冲突",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("已合并态缺 %q:\n%s", want, got)
		}
	}
	if !strings.Contains(got, "结论：**Go**") {
		t.Fatalf("状态注记不应改变裁决:\n%s", got)
	}

	draft := prContextStub()
	draft.Draft = true
	if got := out(draft); !strings.Contains(got, "｜状态：草稿（Draft）｜意见：") {
		t.Fatalf("草稿态应标注:\n%s", got)
	}
}
