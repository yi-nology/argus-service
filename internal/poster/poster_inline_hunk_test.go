package poster

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yi-nology/go-git-platform/model"

	"github.com/yi-nology/argus/internal/argusctx"
	"github.com/yi-nology/argus/internal/domain"
	"github.com/yi-nology/argus/internal/plugin"
	"github.com/yi-nology/argus/internal/reportview"
	"github.com/yi-nology/argus/internal/storage"
)

func TestParseDiffHunkLines(t *testing.T) {
	diffText := strings.Join([]string{
		"diff --git a/a.go b/a.go",
		"--- a/a.go",
		"+++ b/a.go",
		"@@ -1,3 +5,4 @@ func foo()",
		" ctxLine5",
		"-deletedOld",
		"+addedLine6",
		"+addedLine7",
		" ctxLine8",
		"diff --git a/deleted.go b/deleted.go",
		"--- a/deleted.go",
		"+++ /dev/null",
		"@@ -1,2 +0,0 @@",
		"-gone1",
		"-gone2",
	}, "\n")

	m := parseDiffHunkLines(diffText)
	linesA := m["a.go"]
	for _, want := range []int{5, 6, 7, 8} {
		if _, ok := linesA[want]; !ok {
			t.Fatalf("a.go 应包含合法行 %d，got %v", want, linesA)
		}
	}
	for _, bad := range []int{4, 9, 99} {
		if _, ok := linesA[bad]; ok {
			t.Fatalf("a.go 不应包含越界行 %d", bad)
		}
	}
	if _, ok := m["deleted.go"]; ok {
		t.Fatal("已删除文件（+++ /dev/null）不应有新侧合法行")
	}
	if parseDiffHunkLines("   ") != nil {
		t.Fatal("空 diff 应返回 nil")
	}
	if _, ok := parseHunkNewStart("@@ malformed @@"); ok {
		t.Fatal("非法 hunk 头应返回 false")
	}
	if _, ok := parseHunkNewStart("@@ -1,1 +0,0 @@"); ok {
		t.Fatal("0 行起始 hunk 应返回 false")
	}
	if isSelfReviewError(nil) {
		t.Fatal("nil 错误不应判为自审限制")
	}
	// 验证 "\ No newline at end of file" 不推进新侧行号
	noNL := parseDiffHunkLines("+++ b/n.go\t2026-01-01\n@@ -1,1 +1,2 @@\n+line1\n\\ No newline at end of file\n+line2\n")
	if _, ok := noNL["n.go"][2]; !ok {
		t.Fatalf("No newline 标记后应正确计入第 2 行，got %v", noNL["n.go"])
	}
}

func TestPrepareInlineDropsOutOfHunkLine(t *testing.T) {
	p := &Poster{Log: &testNopLogger{}}
	diff := &plugin.DiffContext{
		Text: "diff --git a/a.go b/a.go\n--- a/a.go\n+++ b/a.go\n@@ -1,2 +10,3 @@\n ctx10\n+add11\n ctx12\n",
		Files: []plugin.DiffFile{
			{Path: "a.go", Included: true},
		},
	}
	rep := reportview.Report{
		Findings: []domain.Finding{
			{File: "a.go", Line: 11, Severity: "high", Comment: "valid"},
			{File: "a.go", Line: 99, Severity: "high", Comment: "out-of-hunk"},
		},
	}
	comments := p.prepareInline(&storage.Task{ID: "t-hunk"}, diff, &rep)
	if len(comments) != 1 || comments[0].Line != 11 {
		t.Fatalf("应仅保留 hunk 内的行 11，剔除行 99: got %+v", comments)
	}
	if len(rep.Degraded) == 0 || !strings.Contains(strings.Join(rep.Degraded, "\n"), "diff") {
		t.Fatalf("越界剔除必须在 rep.Degraded 留痕，got %v", rep.Degraded)
	}
}

func TestCreateReviewFallback_NonSelfReview422PreservesEvent(t *testing.T) {
	fp := newFakePlatform()
	// 第 1 次带行内意见被平台 422 拒绝（非自审），第 2 次剥离行内意见成功
	fp.reviewErrs = []error{errors.New("422 Unprocessable Entity: line could not be resolved")}

	store, err := storage.Open(filepath.Join(t.TempDir(), "fb422.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	sdk := argusctx.NewSDKCtxStubbed(&testNopLogger{}, nil)
	sdk.RegisterProvider("gitea", fp)
	p := &Poster{SDK: sdk, Store: store, Version: "v-test", Log: &testNopLogger{}}

	pr := plugin.PRContext{Platform: "gitea", Owner: "o", Repo: "r", Number: "1", HeadSHA: "h1"}
	rep := reportview.Report{
		TaskID: "t-422", HeadSHA: "h1", VerdictText: "⛔ 需修改",
		Findings: []domain.Finding{{File: "a.go", Line: 10, Severity: "high", Comment: "bug"}},
	}
	comments := []model.ReviewComment{{Path: "a.go", Line: 10, Body: "bug"}}

	posted := p.sendReview(context.Background(), pr, rep, "request_changes", comments)
	if posted != 0 {
		t.Fatalf("无行内兜底成功后 postedInline 应为 0，got %d", posted)
	}
	if fp.reviewCount() != 2 {
		t.Fatalf("应发起 2 次 CreateReview（首次 422 -> 同 event 去行内重试），got %d", fp.reviewCount())
	}
	last := fp.lastReview()
	if last.Event != "REQUEST_CHANGES" {
		t.Fatalf("非自审 422 必须保留原始 REQUEST_CHANGES 门禁，got %s", last.Event)
	}
	if strings.Contains(last.Body, "当前账号与 PR 作者相同") {
		t.Fatalf("非自审 422 严禁伪造同作者告警: %s", last.Body)
	}
	if strings.Contains(last.Body, "行内已标 1 条") {
		t.Fatalf("兜底纯评论正文不得谎称行内已标 1 条: %s", last.Body)
	}
}

func TestCreateReviewFallback_SelfReviewDegradesToComment(t *testing.T) {
	fp := newFakePlatform()
	fp.reviewErrs = []error{errors.New("403: reject your own pull is not allowed")}

	store, err := storage.Open(filepath.Join(t.TempDir(), "fbself.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	sdk := argusctx.NewSDKCtxStubbed(&testNopLogger{}, nil)
	sdk.RegisterProvider("gitea", fp)
	p := &Poster{SDK: sdk, Store: store, Version: "v-test", Log: &testNopLogger{}}

	pr := plugin.PRContext{Platform: "gitea", Owner: "o", Repo: "r", Number: "1", HeadSHA: "h1"}
	rep := reportview.Report{TaskID: "t-self", HeadSHA: "h1", VerdictText: "⛔ 需修改"}
	comments := []model.ReviewComment{{Path: "a.go", Line: 10, Body: "bug"}}

	posted := p.sendReview(context.Background(), pr, rep, "request_changes", comments)
	if posted != 1 {
		t.Fatalf("自审降级 COMMENT 保留行内意见时 postedInline 应为 1，got %d", posted)
	}
	last := fp.lastReview()
	if last.Event != "COMMENT" || !strings.Contains(last.Body, "PR 作者相同") {
		t.Fatalf("真实自审错误应降级 COMMENT 并附真实说明，got event=%s body=%s", last.Event, last.Body)
	}

	// 非自审 422 去行内后仍触发自审限制 → 最终安全降级纯 COMMENT
	fp2 := newFakePlatform()
	fp2.reviewErrs = []error{
		errors.New("422: line out of range"),
		errors.New("403: cannot approve your own pull request"),
		nil,
	}
	sdk2 := argusctx.NewSDKCtxStubbed(&testNopLogger{}, nil)
	sdk2.RegisterProvider("gitea", fp2)
	p2 := &Poster{SDK: sdk2, Store: store, Version: "v-test", Log: &testNopLogger{}}
	rep2 := reportview.Report{TaskID: "t-422-self", HeadSHA: "h2", VerdictText: "✅ 通过"}
	if posted2 := p2.sendReview(context.Background(), pr, rep2, "approve", comments); posted2 != 0 || fp2.reviewCount() != 3 {
		t.Fatalf("422→去行内撞自审→纯COMMENT 期望 3 次且 posted=0，got count=%d posted=%d", fp2.reviewCount(), posted2)
	}
}
