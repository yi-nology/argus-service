// comment_resolver_test.go —— 评论型 Key 的解析规则与判定边界。
package effect

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/yi-nology/argus/internal/storage"
)

// fakeCommentFinder 记录调用参数并返回预设结果。总结评论与决策简报两族
// 查询分开计数：Key 前缀决定走哪一族，互查即测试失败。
type fakeCommentFinder struct {
	id    int64
	found bool
	err   error
	calls []struct {
		platform, owner, repo, number, taskID, headSHA string
	}

	decisionID    int64
	decisionFound bool
	decisionErr   error
	decisionCalls []struct {
		platform, owner, repo, number, taskID, headSHA string
	}
}

func (f *fakeCommentFinder) FindTaskComment(_ context.Context, platform, owner, repo, number, taskID, headSHA string) (int64, bool, error) {
	f.calls = append(f.calls, struct{ platform, owner, repo, number, taskID, headSHA string }{platform, owner, repo, number, taskID, headSHA})
	return f.id, f.found, f.err
}

func (f *fakeCommentFinder) FindDecisionComment(_ context.Context, platform, owner, repo, number, taskID, headSHA string) (int64, bool, error) {
	f.decisionCalls = append(f.decisionCalls, struct{ platform, owner, repo, number, taskID, headSHA string }{platform, owner, repo, number, taskID, headSHA})
	return f.decisionID, f.decisionFound, f.decisionErr
}

func TestParseCommentKey(t *testing.T) {
	valid := map[string]commentKey{
		"comment:summary:t-1:sha-1":           {kind: "summary", taskID: "t-1", headSHA: "sha-1"},
		"comment:summary:t-1:":                {kind: "summary", taskID: "t-1", headSHA: ""},
		"comment:rotate:t-2:sha-2:42":         {kind: "rotate", taskID: "t-2", headSHA: "sha-2", oldID: 42},
		"comment:rotate:t-2::42":              {kind: "rotate", taskID: "t-2", headSHA: "", oldID: 42},
		"comment:decision:t-3:sha-3":          {kind: "decision", taskID: "t-3", headSHA: "sha-3"},
		"comment:decision:t-3:":               {kind: "decision", taskID: "t-3", headSHA: ""},
		"comment:decision:rotate:t-4:sha-4:7": {kind: "decision-rotate", taskID: "t-4", headSHA: "sha-4", oldID: 7},
		"comment:decision:rotate:t-4::7":      {kind: "decision-rotate", taskID: "t-4", headSHA: "", oldID: 7},
	}
	for key, want := range valid {
		got, ok := parseCommentKey(key)
		if !ok || got != want {
			t.Errorf("parseCommentKey(%q) = %+v,%v want %+v", key, got, ok, want)
		}
	}
	for _, key := range []string{
		"", "argus:summary:t:s", "comment:unknown:t:s", "comment:summary:t",
		"comment:summary::s", "comment:summary:t:s:extra", "comment:rotate:t:s",
		"comment:rotate:t:s:0", "comment:rotate:t:s:-1", "comment:rotate:t:s:abc",
		"comment:start:t:s", "comment:decision:t", "comment:decision::s",
		"comment:decision:t:s:extra", "comment:decision:rotate:t:s",
		"comment:decision:rotate:t:s:0", "comment:decision:rotate:t:s:abc",
		"comment:decision:other:t:s:1", "comment:decision:rotate::s:1",
	} {
		if got, ok := parseCommentKey(key); ok {
			t.Errorf("parseCommentKey(%q) 应拒绝，got %+v", key, got)
		}
	}
}

func TestParsePRResource(t *testing.T) {
	cases := []struct {
		resource, platform, owner, repo, number string
		ok                                      bool
	}{
		{"pr:github:owner/repo#42", "github", "owner", "repo", "42", true},
		{"pr:gitlab:group/sub/repo#9", "gitlab", "group/sub", "repo", "9", true},
		// 编码器 tenant.Key 形态（prEffectResource 连 default 都带前缀）。
		{"default/pr:github:owner/repo#42", "github", "owner", "repo", "42", true},
		{"tenant-a/pr:gitlab:group/sub/repo#9", "gitlab", "group/sub", "repo", "9", true},
		{"", "", "", "", "", false},
		{"pr", "", "", "", "", false},
		{"x:github:o/r#1", "", "", "", "", false},
		{"pr::o/r#1", "", "", "", "", false},
		{"pr:github:o/r", "", "", "", "", false},
		{"pr:github:o/r#", "", "", "", "", false},
		{"pr:github:#1", "", "", "", "", false},
		{"pr:github:repo#1", "", "", "", "", false},
		{"pr:github:owner/#1", "", "", "", "", false},
	}
	for _, c := range cases {
		p, o, r, n, ok := parsePRResource(c.resource)
		if ok != c.ok || p != c.platform || o != c.owner || r != c.repo || n != c.number {
			t.Errorf("parsePRResource(%q) = (%q,%q,%q,%q,%v), want (%q,%q,%q,%q,%v)",
				c.resource, p, o, r, n, ok, c.platform, c.owner, c.repo, c.number, c.ok)
		}
	}
}

func TestCommentResolverSummaryFound(t *testing.T) {
	finder := &fakeCommentFinder{id: 123, found: true}
	res, ok, err := NewCommentResolver(finder).Resolve(context.Background(), storage.UncertainSideEffect{
		Key:      "comment:summary:t-1:sha-1",
		Resource: "pr:github:acme/widgets#17",
	})
	if err != nil || !ok || !res.Applied || res.Reason != "comment marker found" {
		t.Fatalf("Resolve = %+v,%v,%v", res, ok, err)
	}
	var payload commentResolutionPayload
	if err := json.Unmarshal(res.Result.Payload, &payload); err != nil || payload.CommentID != 123 {
		t.Fatalf("结果载荷 = %q, err=%v", res.Result.Payload, err)
	}
	if len(finder.calls) != 1 {
		t.Fatalf("finder 调用次数 = %d", len(finder.calls))
	}
	call := finder.calls[0]
	if call.platform != "github" || call.owner != "acme" || call.repo != "widgets" ||
		call.number != "17" || call.taskID != "t-1" || call.headSHA != "sha-1" {
		t.Errorf("finder 参数错: %+v", call)
	}
}

func TestCommentResolverRotateFoundNestedGroup(t *testing.T) {
	finder := &fakeCommentFinder{id: 9, found: true}
	res, ok, err := NewCommentResolver(finder).Resolve(context.Background(), storage.UncertainSideEffect{
		Key:      "comment:rotate:t-2:sha-2:88",
		Resource: "pr:gitlab:group/sub/repo#3",
	})
	if err != nil || !ok || !res.Applied {
		t.Fatalf("Resolve = %+v,%v,%v", res, ok, err)
	}
	call := finder.calls[0]
	if call.platform != "gitlab" || call.owner != "group/sub" || call.repo != "repo" ||
		call.number != "3" || call.taskID != "t-2" || call.headSHA != "sha-2" {
		t.Errorf("finder 参数错: %+v", call)
	}
}

func TestCommentResolverDecisionUsesDecisionFinder(t *testing.T) {
	// 决策简报表必须走 FindDecisionComment（锚点 argus:decision），且
	// 不能误用总结评论的 FindTaskComment（锚点 argus:report）——两族证据
	// 互查会把「总结评论在」当成「决策简报已生效」。
	for _, key := range []string{
		"comment:decision:t-9:sha-9",
		"comment:decision:rotate:t-9:sha-9:31",
	} {
		finder := &fakeCommentFinder{decisionID: 321, decisionFound: true}
		res, ok, err := NewCommentResolver(finder).Resolve(context.Background(), storage.UncertainSideEffect{
			Key:      key,
			Resource: "pr:github:acme/widgets#17",
		})
		if err != nil || !ok || !res.Applied {
			t.Fatalf("%s Resolve = %+v,%v,%v", key, res, ok, err)
		}
		if len(finder.calls) != 0 {
			t.Errorf("%s 不应查总结评论: %v", key, finder.calls)
		}
		if len(finder.decisionCalls) != 1 {
			t.Fatalf("%s 决策查询次数 = %d", key, len(finder.decisionCalls))
		}
		call := finder.decisionCalls[0]
		if call.taskID != "t-9" || call.headSHA != "sha-9" || call.owner != "acme" {
			t.Errorf("%s 决策查询参数错: %+v", key, call)
		}
		var payload commentResolutionPayload
		if err := json.Unmarshal(res.Result.Payload, &payload); err != nil || payload.CommentID != 321 {
			t.Fatalf("%s 结果载荷 = %q, err=%v", key, res.Result.Payload, err)
		}
	}
}

func TestCommentResolverDecisionMarkerAbsentIsRetryable(t *testing.T) {
	finder := &fakeCommentFinder{decisionFound: false}
	res, ok, err := NewCommentResolver(finder).Resolve(context.Background(), storage.UncertainSideEffect{
		Key:      "comment:decision:t-10:sha-10",
		Resource: "pr:gitlab:group/sub/repo#4",
	})
	if err != nil || !ok {
		t.Fatalf("Resolve = %+v,%v,%v", res, ok, err)
	}
	if res.Applied || !res.ForceRetryable || res.Reason != "comment marker absent" {
		t.Fatalf("决策简报未命中应显式可重试: %+v", res)
	}
	if len(finder.calls) != 0 || len(finder.decisionCalls) != 1 {
		t.Fatalf("查询分派错: task=%d decision=%d", len(finder.calls), len(finder.decisionCalls))
	}
}

func TestCommentResolverMarkerAbsentIsRetryable(t *testing.T) {
	finder := &fakeCommentFinder{found: false}
	res, ok, err := NewCommentResolver(finder).Resolve(context.Background(), storage.UncertainSideEffect{
		Key:      "comment:summary:t-3:",
		Resource: "pr:gitea:o/r#1",
	})
	if err != nil || !ok {
		t.Fatalf("Resolve = %+v,%v,%v", res, ok, err)
	}
	if res.Applied || !res.ForceRetryable || res.Reason != "comment marker absent" {
		t.Fatalf("未命中应显式可重试: %+v", res)
	}
}

func TestCommentResolverFinderErrorIsNotSkipped(t *testing.T) {
	boom := errors.New("list failed")
	finder := &fakeCommentFinder{err: boom}
	_, ok, err := NewCommentResolver(finder).Resolve(context.Background(), storage.UncertainSideEffect{
		Key:      "comment:summary:t-4:sha",
		Resource: "pr:github:o/r#1",
	})
	if !ok || !errors.Is(err, boom) {
		t.Fatalf("查询失败应作为错误返回（不可静默跳过）: ok=%v err=%v", ok, err)
	}
}

func TestCommentResolverUnsupportedInputs(t *testing.T) {
	finder := &fakeCommentFinder{id: 1, found: true}
	r := NewCommentResolver(finder)
	cases := []storage.UncertainSideEffect{
		{Key: "branch:push:t-1", Resource: "pr:github:o/r#1"},
		{Key: "comment:summary:t-1:sha", Resource: "repo:o/r#1"},
		{Key: "comment:summary:t-1:sha", Resource: "pr:github:o/r#"},
	}
	for _, u := range cases {
		if _, ok, err := r.Resolve(context.Background(), u); ok || err != nil {
			t.Errorf("Resolve(%+v) 应 ok=false,nil；实得 ok=%v err=%v", u, ok, err)
		}
	}
	if len(finder.calls) != 0 {
		t.Fatalf("不支持的输入不应查询平台: %v", finder.calls)
	}

	if _, ok, err := (*CommentResolver)(nil).Resolve(context.Background(), cases[0]); ok || err != nil {
		t.Fatalf("nil resolver 应跳过: ok=%v err=%v", ok, err)
	}
	if _, ok, err := NewCommentResolver(nil).Resolve(context.Background(), cases[0]); ok || err != nil {
		t.Fatalf("nil finder 应跳过: ok=%v err=%v", ok, err)
	}
}

func TestCommentResolverRejectsInvalidCommentID(t *testing.T) {
	finder := &fakeCommentFinder{id: 0, found: true}
	_, ok, err := NewCommentResolver(finder).Resolve(context.Background(), storage.UncertainSideEffect{
		Key:      "comment:summary:t-5:sha",
		Resource: "pr:github:o/r#1",
	})
	if !ok || err == nil {
		t.Fatalf("命中但 ID 非法应报错: ok=%v err=%v", ok, err)
	}
}
