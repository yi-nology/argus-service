// poster_decision_test.go —— 简报评论发送与成功留痕钉测试（#137 易用性）。
// 线上悬案（decision_posted Info 不可见）的代码面裁决：Post 全链在
// rep.Decision 非空时必然（a）创建独立评论（b）打 Info——本测试钉死两点。
package poster

import (
	"context"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/oekit/logx"
	"github.com/yi-nology/go-git-platform/model"

	"github.com/yi-nology/argus/internal/argusctx"
	"github.com/yi-nology/argus/internal/plugin"
	"github.com/yi-nology/argus/internal/reportview"
	"github.com/yi-nology/argus/internal/storage"
)

// captureLogger 记录 Info 消息（其余方法空实现，方法集对齐 testNopLogger）。
type captureLogger struct {
	testNopLogger
	mu    sync.Mutex
	infos []string
}

func (c *captureLogger) Info(msg string, _ ...any) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.infos = append(c.infos, msg)
}
func (c *captureLogger) WithCtx(context.Context) logx.Logger { return c }
func (c *captureLogger) WithService(string) logx.Logger      { return c }
func (c *captureLogger) WithAttrs(...logx.Attr) logx.Logger  { return c }
func (c *captureLogger) WithGroup(string) logx.Logger        { return c }

func (c *captureLogger) has(msg string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, m := range c.infos {
		if m == msg {
			return true
		}
	}
	return false
}

// TestPostDecisionComment 简报评论创建 + decision_posted 留痕。
func TestPostDecisionComment(t *testing.T) {
	fp := &decCountingPlatform{}
	store, err := storage.Open(filepath.Join(t.TempDir(), "p.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	lg := &captureLogger{}
	sdk := argusctx.NewSDKCtxStubbed(lg, nil) // provider 经 RegisterProvider 注入
	sdk.RegisterProvider("gitea", fp)
	p := &Poster{SDK: sdk, Store: store, Version: "v-test", Log: lg}
	task := &storage.Task{ID: "t-dec-1", Kind: "code_review", Platform: "gitea",
		Owner: "o", Repo: "r", Number: "1", Status: "running"}
	if err := store.CreateTask(context.Background(), task); err != nil {
		t.Fatal(err)
	}
	pr := plugin.PRContext{Platform: "gitea", Owner: "o", Repo: "r", Number: "1",
		HeadSHA: "dec123", Title: "t", Body: "b"}
	rep := reportview.Report{TaskID: task.ID, HeadSHA: "dec123",
		Decision: "## 📋 合入决策简报\n\n> 结论：**Go**\n"}
	if _, err := p.Post(context.Background(), task, pr, nil, "approve", rep); err != nil {
		t.Fatalf("Post: %v", err)
	}
	if !fp.createdWithPrefix("## 📋 合入决策简报") {
		t.Fatal("简报评论未创建（CreateIssueComment 未收到决策简报正文）")
	}
	if !lg.has("argus.poster.decision_posted") {
		t.Fatalf("decision_posted 未留痕——infos=%v", lg.infos)
	}
}

// TestPostNoDecisionNoComment 空 Decision（detailed 模式）零简报零日志。
func TestPostNoDecisionNoComment(t *testing.T) {
	fp := &decCountingPlatform{}
	store, err := storage.Open(filepath.Join(t.TempDir(), "p2.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	lg := &captureLogger{}
	sdk := argusctx.NewSDKCtxStubbed(lg, nil)
	sdk.RegisterProvider("gitea", fp)
	p := &Poster{SDK: sdk, Store: store, Version: "v-test", Log: lg}
	task := &storage.Task{ID: "t-dec-2", Kind: "code_review", Platform: "gitea",
		Owner: "o", Repo: "r", Number: "2", Status: "running"}
	if err := store.CreateTask(context.Background(), task); err != nil {
		t.Fatal(err)
	}
	pr := plugin.PRContext{Platform: "gitea", Owner: "o", Repo: "r", Number: "2",
		HeadSHA: "dec456", Title: "t", Body: "b"}
	rep := reportview.Report{TaskID: task.ID, HeadSHA: "dec456"}
	if _, err := p.Post(context.Background(), task, pr, nil, "approve", rep); err != nil {
		t.Fatalf("Post: %v", err)
	}
	if fp.createdWithPrefix("## 📋 合入决策简报") {
		t.Fatal("detailed 模式不应发简报")
	}
	if lg.has("argus.poster.decision_posted") {
		t.Fatal("detailed 模式不应打 decision_posted")
	}
}

// decCountingPlatform 记录 CreateIssueComment 正文的最小 Provider 桩。
type decCountingPlatform struct {
	mu     sync.Mutex
	nextID int64
	bodies []string
	fakePlatform
}

func (f *decCountingPlatform) CreateIssueComment(_ context.Context, _, _, _, body string) (*model.IssueComment, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nextID++
	f.bodies = append(f.bodies, body)
	return &model.IssueComment{ID: f.nextID, Body: body, CreatedAt: time.Now()}, nil
}

// CreateNote 走真实平台的 DiffManager 主路（argusctx.CreateIssueComment 对
// 实现 DiffManager 的 provider 只走 CreateNote，不再回退 IssueManager）；
// 把正文记账到同一列表以复用断言。
func (f *decCountingPlatform) CreateNote(ctx context.Context, _, _, _, body string) (string, error) {
	c, err := f.CreateIssueComment(ctx, "", "", "", body)
	if err != nil {
		return "", err
	}
	return strconv.FormatInt(c.ID, 10), nil
}

func (f *decCountingPlatform) createdWithPrefix(pfx string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, b := range f.bodies {
		if strings.HasPrefix(b, pfx) {
			return true
		}
	}
	return false
}
