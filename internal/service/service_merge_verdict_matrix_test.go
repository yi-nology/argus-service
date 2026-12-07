// service_merge_verdict_matrix_test.go —— request_changes 一票否决矩阵（v10.0.0
// 头条修复此前零自动化测试，仅人工实测）+ SystemInfo/MergeDecisionBasis 读面钉。
//
// 矩阵口径（与 docs/archive/releases/v10.0.0.md 一致）：
//   - 任一评审 verdict=request_changes 即否决（0 阻断发现 + CI 绿也不放行）；
//   - approve/comment 不拦；
//   - 同 head 多审查任务混合 verdict 取最严（早期 request_changes 不被后期
//     approve 遮蔽）。
package service

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/oekit/logx"
	"github.com/yi-nology/go-git-platform/model"
	"github.com/yi-nology/go-git-platform/provider"

	"github.com/yi-nology/argus/internal/argusctx"
	"github.com/yi-nology/argus/internal/config"
	"github.com/yi-nology/argus/internal/domain"
	"github.com/yi-nology/argus/internal/storage"
)

// gateStubProvider 只覆写合并门吃的能力面（GetCR + CommitStatuses）。
type gateStubProvider struct {
	provider.Provider
	provider.CommitStatusManager

	cr       *model.ChangeRequest
	statuses []model.CommitStatus
}

func (f *gateStubProvider) Platform() model.Platform { return "gitea" }
func (f *gateStubProvider) Capabilities() provider.CapabilitySet {
	return provider.CapabilitySet{CommitStatuses: true}
}
func (f *gateStubProvider) GetCR(context.Context, string, string, string) (*model.ChangeRequest, error) {
	return f.cr, nil
}
func (f *gateStubProvider) CreateCommitStatus(context.Context, string, string, string, provider.CommitStatusOptions) error {
	return nil
}
func (f *gateStubProvider) ListCommitStatuses(context.Context, string, string, string) ([]model.CommitStatus, error) {
	return f.statuses, nil
}

// newGateSvc 合并门装配：stubbed SDK + 内存库。
func newGateSvc(t *testing.T, cr *model.ChangeRequest, statuses []model.CommitStatus) *Service {
	t.Helper()
	st, err := storage.Open(filepath.Join(t.TempDir(), "gate-verdict.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	sdk := argusctx.NewSDKCtxStubbed(logx.Nop(), map[string]provider.Provider{
		"gitea": &gateStubProvider{cr: cr, statuses: statuses},
	})
	return &Service{Store: st, Cfg: &config.Config{}, Log: logx.Nop(), SDK: sdk}
}

// seedReview 落一条已完成审查任务（head 对齐）。
func seedReview(t *testing.T, s *Service, id, kind, verdict, head string) {
	t.Helper()
	now := time.Now()
	task := &storage.Task{
		ID: id, Kind: kind, TenantID: "default",
		Platform: "gitea", Owner: "acme", Repo: "app", Number: "7",
		HeadSHA: head, Status: storage.StatusDone, Verdict: verdict,
		CreatedAt: now, FinishedAt: &now,
	}
	if err := s.Store.CreateTask(context.Background(), task); err != nil {
		t.Fatal(err)
	}
}

// seedBlockingFinding 落一条阻断级意见（open + high，无 resolution）。
func seedBlockingFinding(t *testing.T, s *Service, fp, headTask string) {
	t.Helper()
	f := domain.Finding{File: "a.go", Line: 1, Severity: "high", Comment: "x", By: "correctness"}
	if _, err := s.Store.UpsertPrint(context.Background(), "gitea", "acme", "app", "7",
		fp, f, headTask, time.Now()); err != nil {
		t.Fatal(err)
	}
}

// TestEvaluateMergeGateVerdictMatrix verdict × findings × CI 组合矩阵。
func TestEvaluateMergeGateVerdictMatrix(t *testing.T) {
	okCR := &model.ChangeRequest{
		Number: "7", State: model.CRStateOpened, Draft: false,
		HeadSHA: "h1", MergeStatus: "mergeable",
	}
	success := []model.CommitStatus{{State: model.CommitStatusSuccess, Context: "ci"}}

	cases := []struct {
		name       string
		cr         *model.ChangeRequest
		statuses   []model.CommitStatus
		reviews    []struct{ id, kind, verdict, head string }
		blockingFP string
		blockTask  string
		wantOK     bool
		wantFail   string // 期望 firstFailCode；空 = 全过
	}{
		{
			name: "全绿：approve + 无阻断 + CI 绿",
			cr:   okCR, statuses: success,
			reviews: []struct{ id, kind, verdict, head string }{
				{"t-1", "code_review", "approve", "h1"},
			},
			wantOK: true,
		},
		{
			name: "comment 不拦：0 阻断 + CI 绿",
			cr:   okCR, statuses: success,
			reviews: []struct{ id, kind, verdict, head string }{
				{"t-1", "code_review", "comment", "h1"},
			},
			wantOK: true,
		},
		{
			name: "request_changes 一票否决：0 阻断 + CI 绿仍不放行",
			cr:   okCR, statuses: success,
			reviews: []struct{ id, kind, verdict, head string }{
				{"t-1", "code_review", "request_changes", "h1"},
			},
			wantOK:   false,
			wantFail: "no_request_changes",
		},
		{
			name: "多任务混合：早期 request_changes 不被后期 approve 遮蔽",
			cr:   okCR, statuses: success,
			reviews: []struct{ id, kind, verdict, head string }{
				{"t-old", "requirement_compliance", "request_changes", "h1"},
				{"t-new", "code_review", "approve", "h1"},
			},
			wantOK:   false,
			wantFail: "no_request_changes",
		},
		{
			name: "多任务混合反向：approve 在前 request_changes 在后同样否决",
			cr:   okCR, statuses: success,
			reviews: []struct{ id, kind, verdict, head string }{
				{"t-a", "code_review", "approve", "h1"},
				{"t-b", "visual_check", "request_changes", "h1"},
			},
			wantOK:   false,
			wantFail: "no_request_changes",
		},
		{
			name: "阻断发现否决：approve + CI 绿但有 open high",
			cr:   okCR, statuses: success,
			reviews: []struct{ id, kind, verdict, head string }{
				{"t-1", "code_review", "approve", "h1"},
			},
			blockingFP: "fpblock000000001", blockTask: "t-1",
			wantOK: false, wantFail: "no_blocking_findings",
		},
		{
			name: "CI 未知 fail-closed：approve + 无阻断但 CI unknown",
			cr:   okCR, statuses: nil, // 无 statuses → unknown
			reviews: []struct{ id, kind, verdict, head string }{
				{"t-1", "code_review", "approve", "h1"},
			},
			wantOK: false, wantFail: "ci_pass",
		},
		{
			name:     "CI failure 否决",
			cr:       okCR,
			statuses: []model.CommitStatus{{State: model.CommitStatusFailure, Context: "ci"}},
			reviews: []struct{ id, kind, verdict, head string }{
				{"t-1", "code_review", "approve", "h1"},
			},
			wantOK: false, wantFail: "ci_pass",
		},
		{
			name:     "draft 否决（not_draft 门）",
			cr:       &model.ChangeRequest{Number: "7", State: model.CRStateOpened, Draft: true, HeadSHA: "h1", MergeStatus: "mergeable"},
			statuses: success,
			reviews: []struct{ id, kind, verdict, head string }{
				{"t-1", "code_review", "approve", "h1"},
			},
			wantOK: false, wantFail: "not_draft",
		},
		{
			name: "无已完成审查：review_done 否决",
			cr:   okCR, statuses: success,
			wantOK: false, wantFail: "review_done",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := newGateSvc(t, tc.cr, tc.statuses)
			ctx := ContextWithScope(context.Background(), "admin")
			for _, r := range tc.reviews {
				seedReview(t, s, r.id, r.kind, r.verdict, r.head)
			}
			if tc.blockingFP != "" {
				seedBlockingFinding(t, s, tc.blockingFP, tc.blockTask)
			}
			g, err := evaluateMergeGate(s, ctx, "gitea", "acme", "app", "7", "")
			if err != nil {
				t.Fatalf("evaluateMergeGate: %v", err)
			}
			if g.Eligible != tc.wantOK {
				t.Fatalf("Eligible=%v want %v (checks=%+v)", g.Eligible, tc.wantOK, g.Checks)
			}
			if tc.wantFail == "" {
				if code := g.firstFailCode(); code != "" {
					t.Fatalf("期望全过，firstFail=%s (checks=%+v)", code, g.Checks)
				}
				return
			}
			if code := g.firstFailCode(); code != tc.wantFail {
				t.Fatalf("firstFail=%s want %s (checks=%+v)", code, tc.wantFail, g.Checks)
			}
		})
	}
}
