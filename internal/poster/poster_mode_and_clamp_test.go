package poster

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yi-nology/go-git-platform/model"

	"github.com/yi-nology/argus/internal/argusctx"
	"github.com/yi-nology/argus/internal/domain"
	"github.com/yi-nology/argus/internal/plugin"
	"github.com/yi-nology/argus/internal/reportmode"
	"github.com/yi-nology/argus/internal/reportview"
	"github.com/yi-nology/argus/internal/storage"
)

func TestPostSimpleModeOnlyDecision(t *testing.T) {
	fp := newFakePlatform()
	store, err := storage.Open(filepath.Join(t.TempDir(), "simple.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	lg := &captureLogger{}
	sdk := argusctx.NewSDKCtxStubbed(lg, nil)
	sdk.RegisterProvider("gitea", fp)
	p := &Poster{SDK: sdk, Store: store, Version: "v-test", Log: lg}

	task := &storage.Task{ID: "t-simple-1", Kind: "code_review", Platform: "gitea",
		Owner: "o", Repo: "r", Number: "1", Status: "running"}
	if err := store.CreateTask(context.Background(), task); err != nil {
		t.Fatal(err)
	}
	pr := plugin.PRContext{Platform: "gitea", Owner: "o", Repo: "r", Number: "1", HeadSHA: "h1"}
	rep := reportview.Report{
		TaskID:      task.ID,
		HeadSHA:     "h1",
		ReportMode:  reportmode.Simple,
		Decision:    "## 📋 合入决策简报\n\n> 结论：**No-Go**\n",
		VerdictText: "⛔ 需修改",
		Findings:    []domain.Finding{{File: "a.go", Line: 3, Severity: "high", Comment: "bug"}},
	}
	res, err := p.Post(context.Background(), task, pr, nil, "request_changes", rep)
	if err != nil {
		t.Fatalf("Post: %v", err)
	}
	if res.InlinePosted != 0 {
		t.Fatalf("simple 模式不得发行内评论，got %d", res.InlinePosted)
	}
	if len(fp.comments) != 1 || !strings.HasPrefix(fp.comments[0].Body, "## 📋 合入决策简报") {
		t.Fatalf("simple 模式应仅发 1 条决策简报评论，got count=%d", len(fp.comments))
	}
	if fp.reviewCount() != 1 || len(fp.lastReview().Comments) != 0 {
		t.Fatalf("simple 模式应发纯结论评审事件（0 条行内），reviews=%d inline=%d",
			fp.reviewCount(), len(fp.lastReview().Comments))
	}
	if res.SummaryCommentID != fp.comments[0].ID {
		t.Fatalf("simple 模式 SummaryCommentID 应指向简报评论: got=%d want=%d", res.SummaryCommentID, fp.comments[0].ID)
	}
}

func TestPostBothModeDecisionBeforeDetailed(t *testing.T) {
	fp := newFakePlatform()
	store, err := storage.Open(filepath.Join(t.TempDir(), "both.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	lg := &captureLogger{}
	sdk := argusctx.NewSDKCtxStubbed(lg, nil)
	sdk.RegisterProvider("gitea", fp)
	p := &Poster{SDK: sdk, Store: store, Version: "v-test", Log: lg}

	task := &storage.Task{ID: "t-both-1", Kind: "code_review", Platform: "gitea",
		Owner: "o", Repo: "r", Number: "2", Status: "running"}
	if err := store.CreateTask(context.Background(), task); err != nil {
		t.Fatal(err)
	}
	pr := plugin.PRContext{Platform: "gitea", Owner: "o", Repo: "r", Number: "2", HeadSHA: "h2"}
	rep := reportview.Report{
		TaskID:      task.ID,
		HeadSHA:     "h2",
		ReportMode:  reportmode.Both,
		Decision:    "## 📋 合入决策简报\n\n> 结论：**Go**\n",
		VerdictText: "✅ 通过",
	}
	if _, err := p.Post(context.Background(), task, pr, nil, "approve", rep); err != nil {
		t.Fatalf("Post: %v", err)
	}
	if len(fp.comments) != 2 {
		t.Fatalf("both 模式应发 2 条评论（简报+深度），got %d", len(fp.comments))
	}
	if !strings.HasPrefix(fp.comments[0].Body, "## 📋 合入决策简报") {
		t.Fatalf("both 模式简报必须在深度报告之前，第一条=%q", fp.comments[0].Body[:40])
	}
	if !strings.Contains(fp.comments[1].Body, "<!-- argus:report ") {
		t.Fatalf("both 模式第二条应为深度报告，实际=%q", fp.comments[1].Body[:40])
	}
}

func TestPostDecisionUpdatesExistingAnchor(t *testing.T) {
	fp := newFakePlatform()
	store, err := storage.Open(filepath.Join(t.TempDir(), "anchor.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	sdk := argusctx.NewSDKCtxStubbed(&testNopLogger{}, nil)
	sdk.RegisterProvider("gitea", fp)
	p := &Poster{SDK: sdk, Store: store, Version: "v-test", Log: &testNopLogger{}}

	pr := plugin.PRContext{Platform: "gitea", Owner: "o", Repo: "r", Number: "3", HeadSHA: "h3"}
	id1, err := p.postDecisionFor(context.Background(), "t-1", pr, "## 📋 合入决策简报\n\n第一版\n")
	if err != nil || id1 <= 0 {
		t.Fatalf("first postDecisionFor: id=%d err=%v", id1, err)
	}
	id2, err := p.postDecisionFor(context.Background(), "t-2", pr, "## 📋 合入决策简报\n\n第二版\n")
	if err != nil {
		t.Fatalf("second postDecisionFor: err=%v", err)
	}
	if id2 != id1 || len(fp.comments) != 1 {
		t.Fatalf("同 head 二次简报应原地更新而非刷屏新建: id1=%d id2=%d comments=%d", id1, id2, len(fp.comments))
	}
	if !strings.Contains(fp.updated[id1], "第二版") {
		t.Fatalf("更新后正文未落盘: %q", fp.updated[id1])
	}
}

func TestClampCommentBodyPreservesAnchorsAndClosesFences(t *testing.T) {
	header := "<!-- argus:report task_id=t1 head=h1 ver=v1 -->\n"
	tailAnchor := "\n<!-- argus:decision task_id=t1 head=h1 -->"
	long := header + "<details><summary>展开</summary>\n```go\n" + strings.Repeat("a", 70000) + tailAnchor

	got, clamped := clampCommentBody(long, 60000)
	if !clamped {
		t.Fatal("超过 60000 runes 必须触发截断")
	}
	if len([]rune(got)) > 60500 {
		t.Fatalf("截断后长度超标: %d runes", len([]rune(got)))
	}
	if !strings.HasPrefix(got, header) {
		t.Fatal("截断必须保留报告头锚点")
	}
	if !strings.Contains(got, "<!-- argus:decision task_id=t1 head=h1 -->") {
		t.Fatal("截断必须保留尾部决策锚点")
	}
	if strings.Count(got, "```")%2 != 0 {
		t.Fatal("截断后必须闭合未闭合的代码围栏")
	}
	if !strings.Contains(got, "</details>") {
		t.Fatal("截断后必须闭合未闭合的 <details>")
	}
	if !strings.Contains(got, "控制台") {
		t.Fatal("截断尾注必须提示去控制台查看完整报告")
	}
	if same, wasClamped := clampCommentBody("short", 0); wasClamped || same != "short" {
		t.Fatalf("短文本不应被截断: clamped=%v body=%q", wasClamped, same)
	}
}

func TestPostDecisionRotateOnNewHeadAndFallback(t *testing.T) {
	fp := newFakePlatform()
	store, err := storage.Open(filepath.Join(t.TempDir(), "rot.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	sdk := argusctx.NewSDKCtxStubbed(&testNopLogger{}, nil)
	sdk.RegisterProvider("gitea", fp)
	p := &Poster{SDK: sdk, Store: store, Version: "v-test", Log: &testNopLogger{}, BotUsername: "argus-bot"}

	// 先发第一轮简报（head=h1），并标明作者以便 BotUsername 匹配
	pr1 := plugin.PRContext{Platform: "gitea", Owner: "o", Repo: "r", Number: "4", HeadSHA: "h1"}
	id1, err := p.postDecisionFor(context.Background(), "t-rot-1", pr1, "## 📋 合入决策简报\n\n第一轮\n")
	if err != nil || id1 <= 0 {
		t.Fatalf("first: id=%d err=%v", id1, err)
	}
	// 幂等校验：已带锚点的正文不再重复追加
	anchored := appendDecisionAnchor(fp.comments[0].Body, "t-rot-1", "h1")
	if strings.Count(anchored, "<!-- argus:decision ") != 1 {
		t.Fatalf("重复追加了锚点: %q", anchored)
	}

	// 新一轮 head=h2：验证跳过第三方评论 + 轮换删旧建新
	fp.comments[0].Author = &model.CRUser{Username: "argus-bot"}
	fp.comments = append(fp.comments, &model.IssueComment{
		ID:     999,
		Author: &model.CRUser{Username: "other-user"},
		Body:   "fake\n<!-- argus:decision task_id=x head=h1 -->",
	})
	pr2 := plugin.PRContext{Platform: "gitea", Owner: "o", Repo: "r", Number: "4", HeadSHA: "h2"}
	id2, err := p.postDecisionFor(context.Background(), "t-rot-2", pr2, "## 📋 合入决策简报\n\n第二轮\n")
	if err != nil || id2 == id1 {
		t.Fatalf("新 head 应轮换删旧建新: id1=%d id2=%d err=%v", id1, id2, err)
	}

	// simple 模式简报失败应上抛错误（未注册平台触发发送失败）
	sdk2 := argusctx.NewSDKCtxStubbed(&testNopLogger{}, nil)
	pFail := &Poster{SDK: sdk2, Store: store, Version: "v-test", Log: &testNopLogger{}}
	taskSimple := &storage.Task{ID: "t-sf", Kind: "code_review", Platform: "missing-plat", Owner: "o", Repo: "r", Number: "5", Status: "running"}
	_ = store.CreateTask(context.Background(), taskSimple)
	if _, err := pFail.Post(context.Background(), taskSimple,
		plugin.PRContext{Platform: "missing-plat", Owner: "o", Repo: "r", Number: "5", HeadSHA: "h5"},
		nil, "comment", reportview.Report{TaskID: "t-sf", HeadSHA: "h5", ReportMode: reportmode.Simple, Decision: "d"}); err == nil {
		t.Fatal("simple 模式简报失败应上抛错误")
	}
}
