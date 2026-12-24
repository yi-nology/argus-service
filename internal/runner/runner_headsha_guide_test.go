// runner_headsha_guide_test.go —— #304 API/CLI/评论触发任务 head SHA 回填与 RepoGuide 回归测试。

package runner

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/oekit/logx"
	"github.com/yi-nology/go-git-platform/model"
	"github.com/yi-nology/go-git-platform/provider"

	"github.com/yi-nology/argus/internal/argusctx"
	"github.com/yi-nology/argus/internal/config"
	"github.com/yi-nology/argus/internal/dispatch"
	"github.com/yi-nology/argus/internal/domain"
	"github.com/yi-nology/argus/internal/plugin"
	"github.com/yi-nology/argus/internal/storage"
	"github.com/yi-nology/argus/internal/workflow/requirement"
)

// headshaFakeProvider 最小平台桩：GetCR/GetRepo/GetCRDiff/FileManager（评审规范读取）。
type headshaFakeProvider struct {
	provider.Provider
	cr    *model.ChangeRequest
	guide string
}

func (p *headshaFakeProvider) Capabilities() provider.CapabilitySet {
	return provider.CapabilitySet{}
}
func (p *headshaFakeProvider) GetCR(context.Context, string, string, string) (*model.ChangeRequest, error) {
	return p.cr, nil
}
func (p *headshaFakeProvider) GetRepo(context.Context, string, string) (*model.PlatformRepo, error) {
	return &model.PlatformRepo{DefaultBranch: "main"}, nil
}
func (p *headshaFakeProvider) GetCRDiff(context.Context, string, string, string) (*model.MergeDiff, error) {
	return &model.MergeDiff{Files: []*model.ChangedFile{{NewPath: "a.go", Diff: "+x", Additions: 1}}}, nil
}
func (p *headshaFakeProvider) ListCRCommits(context.Context, string, string, string) ([]*model.CRCommit, error) {
	return nil, nil
}
func (p *headshaFakeProvider) ListCommits(context.Context, string, string, provider.ListCommitsOptions) ([]*model.CommitInfo, error) {
	return nil, nil
}
func (p *headshaFakeProvider) ListNotes(context.Context, string, string, string) ([]*model.IssueComment, error) {
	return nil, nil
}
func (p *headshaFakeProvider) ListIssueComments(context.Context, string, string, string) ([]*model.IssueComment, error) {
	return nil, nil
}
func (p *headshaFakeProvider) GetFileContent(_ context.Context, _, _, path, _ string) (string, error) {
	if strings.HasPrefix(path, ".argus/REVIEW.md") || strings.HasSuffix(path, "AGENTS.md") {
		if p.guide != "" {
			return p.guide, nil
		}
	}
	return "", provider.ErrNotFound
}
func (p *headshaFakeProvider) CreateFile(context.Context, string, string, provider.FileOptions) (*model.FileResult, error) {
	return nil, errors.New("not supported")
}
func (p *headshaFakeProvider) UpdateFile(context.Context, string, string, provider.FileOptions) (*model.FileResult, error) {
	return nil, errors.New("not supported")
}
func (p *headshaFakeProvider) DeleteFile(context.Context, string, string, provider.FileDeleteOptions) (*model.FileResult, error) {
	return nil, errors.New("not supported")
}

// #304：prepareContext 回填 head SHA 时必须同步内存 task（接管检查依赖它）。
func TestPrepareContextSyncsTaskHeadSHA(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "headsha.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	ctx := context.Background()
	fake := &headshaFakeProvider{
		cr: &model.ChangeRequest{Number: "1", HeadSHA: "sha-abc", Title: "t", Description: "d",
			SourceBranch: "feat", TargetBranch: "main", State: model.CRStateOpened},
	}
	sdk := argusctx.NewSDKCtxStubbed(logx.Nop(), nil)
	sdk.RegisterProvider("gitea", fake)
	r := &Runner{Store: st, SDK: sdk, Log: logx.Nop(), Cfg: &config.Config{},
		Dispatcher: dispatch.NewDispatcher(dispatch.NewRegistry(), logx.Nop())}

	task := storage.NewTask(domain.TaskKindCodeReview, "gitea", "acme", "app", "1")
	task.ID = "t-head-1"
	if err := st.CreateTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	pr, _, _, stale, err := r.prepareContext(ctx, task, taskKnobs{maxDiffChars: 100_000})
	if err != nil || stale {
		t.Fatalf("prepareContext: err=%v stale=%v", err, stale)
	}
	if pr == nil || pr.HeadSHA != "sha-abc" {
		t.Fatalf("pr.HeadSHA 解析失真：%+v", pr)
	}
	if task.HeadSHA != "sha-abc" {
		t.Fatalf("内存 task.HeadSHA 应同步为 sha-abc，得到 %q", task.HeadSHA)
	}
	got, err := st.GetTask(ctx, task.ID)
	if err != nil || got.HeadSHA != "sha-abc" {
		t.Fatalf("DB head_sha 未回填：%+v err=%v", got, err)
	}

	// 接管检查生效：同 PR 更晚的正式任务存在 → ErrTaskSuperseded。
	newer := storage.NewTask(domain.TaskKindCodeReview, "gitea", "acme", "app", "1")
	newer.ID = "t-head-2"
	newer.HeadSHA = "sha-new"
	newer.CreatedAt = time.Now().Add(time.Hour)
	if err := st.CreateTask(ctx, newer); err != nil {
		t.Fatal(err)
	}
	if err := r.checkCancelled(ctx, task); !errors.Is(err, ErrTaskSuperseded) {
		t.Fatalf("内存 head SHA 同步后接管检查应命中 ErrTaskSuperseded，得到 %v", err)
	}
}

// #304：prepareContext 之后 RepoGuide 必须按已解析的 head SHA 补拉。
func TestRefreshRepoGuideAfterPrepare(t *testing.T) {
	fake := &headshaFakeProvider{guide: "## 评审规范\n- 必看错误处理"}
	sdk := argusctx.NewSDKCtxStubbed(logx.Nop(), nil)
	sdk.RegisterProvider("gitea", fake)
	r := &Runner{SDK: sdk, Log: logx.Nop(), Cfg: &config.Config{}}
	wf := &requirement.Workflow{}
	pr := &plugin.PRContext{Platform: "gitea", Owner: "acme", Repo: "guide-repo", HeadSHA: "sha-abc"}
	refreshRepoGuideAfterPrepare(r, context.Background(), wf, pr)
	if !strings.Contains(wf.RepoGuide, "评审规范") {
		t.Fatalf("RepoGuide 应注入评审规范，得到 %q", wf.RepoGuide)
	}
}
