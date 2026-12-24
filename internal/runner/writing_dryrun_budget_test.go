// writing_dryrun_budget_test.go —— #302 写作面 DryRun 零副作用 + #303 写作面 token 统计回归测试。

package runner

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
	"github.com/oagentkit/llm"
	"github.com/oekit/logx"
	gitmodel "github.com/yi-nology/go-git-platform/model"
	"github.com/yi-nology/go-git-platform/provider"

	"github.com/yi-nology/argus/internal/argusctx"
	"github.com/yi-nology/argus/internal/config"
	"github.com/yi-nology/argus/internal/domain"
	"github.com/yi-nology/argus/internal/plugin"
	"github.com/yi-nology/argus/internal/storage"
	"github.com/yi-nology/argus/internal/writing"
)

// okChatModel 最小可成功模型桩：llm.Client 据此估算并记账 token。
type okChatModel struct{}

func (okChatModel) Generate(context.Context, []*schema.Message, ...model.Option) (*schema.Message, error) {
	return &schema.Message{Role: schema.Assistant, Content: "✅ 未发现问题"}, nil
}
func (okChatModel) Stream(context.Context, []*schema.Message, ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	return nil, errors.New("stream unsupported")
}

// writingStubGen 写作面 LLM 桩（describe JSON / changelog 文本 / CI 归因 JSON）。
type writingStubGen struct{ calls int }

func (g *writingStubGen) Generate(_ context.Context, _ string, _ []*schema.Message) (*schema.Message, error) {
	g.calls++
	return &schema.Message{Role: schema.Assistant, Content: "- 修复登录问题"}, nil
}
func (g *writingStubGen) GenerateJSON(_ context.Context, _ string, _ []*schema.Message, out any) error {
	g.calls++
	switch o := out.(type) {
	case *writing.Description:
		o.Title = "完善登录流程"
		o.Body = "## 变更动机\n登录"
	case *writing.CIAnalysis:
		o.Conclusion = "代码问题"
		o.RootCause = "空指针"
		o.Fix = "修复空指针"
	}
	return nil
}
func (g *writingStubGen) UsedTokens() int               { return 0 }
func (g *writingStubGen) RawModel() model.BaseChatModel { return nil }

// writingProviderFake 平台写操作计数桩（DryRun 必须零写调用）。
type writingProviderFake struct {
	provider.Provider
	updateCR    int
	discussions int
	noteWrites  int
	jobs        []gitmodel.JobLog
}

func (p *writingProviderFake) Capabilities() provider.CapabilitySet {
	return provider.CapabilitySet{CILogs: true}
}
func (p *writingProviderFake) UpdateCR(context.Context, string, string, string, provider.UpdateCROptions) (*gitmodel.ChangeRequest, error) {
	p.updateCR++
	return &gitmodel.ChangeRequest{}, nil
}
func (p *writingProviderFake) CreateDiscussion(context.Context, string, string, string, provider.DiscussionOptions) (string, error) {
	p.discussions++
	return "7001", nil
}
func (p *writingProviderFake) ListFailedJobLogs(context.Context, string, string, string) ([]gitmodel.JobLog, error) {
	return p.jobs, nil
}
func (p *writingProviderFake) ListIssueComments(context.Context, string, string, string) ([]*gitmodel.IssueComment, error) {
	return nil, nil
}
func (p *writingProviderFake) CreateIssueComment(context.Context, string, string, string, string) (*gitmodel.IssueComment, error) {
	p.noteWrites++
	return &gitmodel.IssueComment{ID: 1}, nil
}
func (p *writingProviderFake) UpdateIssueComment(context.Context, string, string, string, int64, string) (*gitmodel.IssueComment, error) {
	p.noteWrites++
	return &gitmodel.IssueComment{ID: 1}, nil
}
func (p *writingProviderFake) ListNotes(context.Context, string, string, string) ([]*gitmodel.IssueComment, error) {
	return nil, nil
}
func (p *writingProviderFake) CreateNote(context.Context, string, string, string, string) (string, error) {
	p.noteWrites++
	return "1", nil
}
func (p *writingProviderFake) UpdateNote(context.Context, string, string, string, string, string) (*gitmodel.IssueComment, error) {
	p.noteWrites++
	return &gitmodel.IssueComment{ID: 1}, nil
}

func writingTestRunner(t *testing.T, fake provider.Provider, gen llm.Generator) (*Runner, *storage.Store, context.Context) {
	t.Helper()
	st, err := storage.Open(filepath.Join(t.TempDir(), "writing.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	sdk := argusctx.NewSDKCtxStubbed(logx.Nop(), nil)
	sdk.RegisterProvider("github", fake)
	return &Runner{Cfg: &config.Config{}, Log: logx.Nop(), Store: st, SDK: sdk, LLM: gen}, st, context.Background()
}

func seedWritingTask(t *testing.T, st *storage.Store, ctx context.Context, id, kind string, dryRun bool) *storage.Task {
	t.Helper()
	task := storage.NewTask(kind, "github", "acme", "app", "1")
	task.ID = id
	task.DryRun = dryRun
	task.HeadSHA = "sha-1"
	if kind == domain.TaskKindDiffPreview {
		raw, _ := json.Marshal(map[string]string{plugin.ArtifactDiffInput: "+fmt.Println(1)"})
		task.ArtifactsJSON = string(raw)
	}
	if err := st.CreateTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := st.ClaimNextPending(ctx); err != nil || !ok {
		t.Fatalf("claim task: ok=%v err=%v", ok, err)
	}
	return task
}

// #302：DryRun 下 describe/changelog/ci_analysis 产物只落任务记录，零平台写。
func TestWritingDryRunZeroSideEffects(t *testing.T) {
	fake := &writingProviderFake{jobs: []gitmodel.JobLog{{Name: "unit", Stage: "test", Trace: "panic at x.go:1"}}}
	gen := &writingStubGen{}
	r, st, ctx := writingTestRunner(t, fake, gen)

	// describe：DryRun 不得改写 PR 描述。
	describeTask := seedWritingTask(t, st, ctx, "t-desc-dry", domain.TaskKindDescribe, true)
	pr := &plugin.PRContext{Platform: "github", Owner: "acme", Repo: "app", Number: "1",
		HeadSHA: "sha-1", Title: "t", Body: "old body"}
	if err := r.runWriting(ctx, describeTask, pr, &plugin.DiffContext{Text: "+x"}, nil, time.Now()); err != nil {
		t.Fatalf("describe dry-run: %v", err)
	}

	// changelog：DryRun 不得发表评论。
	changelogTask := seedWritingTask(t, st, ctx, "t-cl-dry", domain.TaskKindChangelog, true)
	if err := r.runWriting(ctx, changelogTask, pr, &plugin.DiffContext{Text: "+x"}, nil, time.Now()); err != nil {
		t.Fatalf("changelog dry-run: %v", err)
	}

	// ci_analysis：DryRun 不得发表评论。
	ciTask := seedWritingTask(t, st, ctx, "t-ci-dry", domain.TaskKindCIAnalysis, true)
	if err := r.runCIAnalysis(ctx, ciTask, nil, time.Now()); err != nil {
		t.Fatalf("ci_analysis dry-run: %v", err)
	}

	if fake.updateCR != 0 || fake.discussions != 0 || fake.noteWrites != 0 {
		t.Fatalf("DryRun 不得产生平台写：updateCR=%d discussions=%d noteWrites=%d",
			fake.updateCR, fake.discussions, fake.noteWrites)
	}
	// 产物仍落任务记录（任务 done）。
	for _, id := range []string{"t-desc-dry", "t-cl-dry", "t-ci-dry"} {
		got, err := st.GetTask(ctx, id)
		if err != nil || got.Status != storage.StatusDone {
			t.Fatalf("任务 %s 应 done：%+v err=%v", id, got, err)
		}
	}
}

// #302 对照：非 DryRun 的 describe 仍正常写回 PR 描述（门不过宽）。
func TestDescribeNonDryRunWritesBack(t *testing.T) {
	fake := &writingProviderFake{}
	gen := &writingStubGen{}
	r, st, ctx := writingTestRunner(t, fake, gen)
	task := seedWritingTask(t, st, ctx, "t-desc-live", domain.TaskKindDescribe, false)
	pr := &plugin.PRContext{Platform: "github", Owner: "acme", Repo: "app", Number: "1",
		HeadSHA: "sha-1", Title: "t", Body: "old body"}
	if err := r.runWriting(ctx, task, pr, &plugin.DiffContext{Text: "+x"}, nil, time.Now()); err != nil {
		t.Fatalf("describe live: %v", err)
	}
	if fake.updateCR != 1 {
		t.Fatalf("非 DryRun 应写回 PR 描述 1 次，得到 %d", fake.updateCR)
	}
}

// #303：真实 llm.NewClient(..., nil)（生产 models.Generate 构造形态）绑定预算后
// UsedTokens 才记账；runDiffPreview 落库 token 不再恒 0。
func TestWritingTokensWithRealUnboundClient(t *testing.T) {
	raw := llm.NewClient(okChatModel{}, "stub", nil)
	beforeRaw := raw.UsedTokens()
	if _, err := raw.Generate(context.Background(), "diff_preview", []*schema.Message{schema.UserMessage("hi")}); err != nil {
		t.Fatalf("raw generate: %v", err)
	}
	if got := usedTokenDelta(raw, beforeRaw); got != 0 {
		t.Fatalf("未绑定预算的 Client UsedTokens 应恒 0（复现前提），得到 %d", got)
	}

	fake := &writingProviderFake{}
	r, st, ctx := writingTestRunner(t, fake, llm.NewClient(okChatModel{}, "stub", nil))
	task := seedWritingTask(t, st, ctx, "t-diff-real", domain.TaskKindDiffPreview, false)
	if err := r.runDiffPreview(ctx, task, llm.NewBudget(100_000), time.Now()); err != nil {
		t.Fatalf("runDiffPreview: %v", err)
	}
	got, err := st.GetTask(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.TokensUsed <= 0 {
		t.Fatalf("diff_preview 任务 token 统计不得为 0，得到 %d", got.TokensUsed)
	}
}
