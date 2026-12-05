package argusctx

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/yi-nology/go-git-platform/model"
	"github.com/yi-nology/go-git-platform/provider"
)

// TestGitcodeHeadSHA 兜底补齐覆盖（coverage 棘轮：该助手 44 行 0% 是主缺口）：
// 成功取 head.sha / 坏序号 / 无令牌 / 平台取数失败 四分支。
func TestGitcodeHeadSHA(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/repos/o/r/pulls/1":
			_, _ = w.Write([]byte(`{"head":{"sha":"deadbeefcafe"}}`))
		case "/repos/o/r/pulls/2":
			_, _ = w.Write([]byte(`{"head":null}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	mk := func(base, tok string) *SDKCtx {
		s := NewSDKCtxStubbed(nopLogx{}, nil)
		s.platformBase = func(string) (string, bool) { return base, false }
		s.rawTokenFor = func(string) string { return tok }
		return s
	}

	if got := gitcodeHeadSHA(mk(srv.URL, "tok"), context.Background(), "o", "r", "1"); got != "deadbeefcafe" {
		t.Fatalf("head.sha 兜底 = %q, want deadbeefcafe", got)
	}
	if got := gitcodeHeadSHA(mk(srv.URL, "tok"), context.Background(), "o", "r", "not-a-number"); got != "" {
		t.Fatalf("坏序号应回空, got %q", got)
	}
	if got := gitcodeHeadSHA(mk(srv.URL, ""), context.Background(), "o", "r", "1"); got != "" {
		t.Fatalf("无令牌应回空, got %q", got)
	}
	if got := gitcodeHeadSHA(mk(srv.URL, "tok"), context.Background(), "o", "r", "2"); got != "" {
		t.Fatalf("head 为空应回空, got %q", got)
	}
	if got := gitcodeHeadSHA(mk("", "tok"), context.Background(), "o", "r", "1"); got != "" {
		t.Fatalf("无 base 应回空（走缺省 API 域会真发网——本例 base 空串应短路）, got %q", got)
	}
}

// TestGitcodeNoteRequestAndCommentIDEdge 错误/短路分支（coverage 棘轮收口）：
// 无令牌/无 base 回 0、非 2xx 原样回码、CommentID 空参与未配基座短路。
func TestGitcodeNoteRequestAndCommentIDEdge(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/repos/o/r/pulls/comments/500" {
			http.Error(w, "boom", http.StatusInternalServerError)
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	mk := func(base, tok string) *SDKCtx {
		s := NewSDKCtxStubbed(nopLogx{}, nil)
		s.platformBase = func(string) (string, bool) { return base, false }
		s.rawTokenFor = func(string) string { return tok }
		return s
	}

	if got := gitcodeNoteRequest(mk(srv.URL, ""), context.Background(), http.MethodDelete, "o", "r", "1", ""); got != 0 {
		t.Fatalf("无令牌应回 0, got %d", got)
	}
	if got := gitcodeNoteRequest(mk(srv.URL, "tok"), context.Background(), http.MethodDelete, "o", "r", "500", ""); got != 500 {
		t.Fatalf("非 2xx 应回原状态码, got %d", got)
	}
	if got := gitcodeNoteRequest(mk(srv.URL, "tok"), context.Background(), http.MethodDelete, "o", "r", "404", ""); got != 404 {
		t.Fatalf("404 应回 404, got %d", got)
	}

	bare := NewSDKCtxStubbed(nopLogx{}, nil) // platformBase/rawTokenFor 为 nil
	if got := gitcodeNoteRequest(bare, context.Background(), http.MethodDelete, "o", "r", "1", ""); got != 0 {
		t.Fatalf("未配基座应回 0, got %d", got)
	}
	if got := gitcodeCommentID(bare, context.Background(), "o", "r", "1", "c2257dbb"); got != 0 {
		t.Fatalf("未配基座应回 0, got %d", got)
	}
	if got := gitcodeCommentID(mk(srv.URL, "tok"), context.Background(), "o", "r", "1", ""); got != 0 {
		t.Fatalf("空 discussionID 应回 0, got %d", got)
	}
}

// ciStatusFake CommitStatusManager 测试替身（EvalCIStatus 覆盖收口）。
type ciStatusFake struct {
	provider.Provider
	statuses []model.CommitStatus
	err      error
}

func (f *ciStatusFake) Capabilities() provider.CapabilitySet {
	return provider.CapabilitySet{CommitStatuses: true}
}

func (f *ciStatusFake) ListCommitStatuses(context.Context, string, string, string) ([]model.CommitStatus, error) {
	return f.statuses, f.err
}

func (f *ciStatusFake) CreateCommitStatus(context.Context, string, string, string, provider.CommitStatusOptions) error {
	return nil
}

// ciNoCapsFake 无 CommitStatuses 能力的替身。
type ciNoCapsFake struct{ provider.Provider }

func (f *ciNoCapsFake) Capabilities() provider.CapabilitySet { return provider.CapabilitySet{} }

// TestEvalCIStatus 合并资格门 CI 判定分支（coverage 棘轮收口：该函数原 0%）：
// 缺 sha / 无 provider / 无能力 / 取数失败 / success / pending / failure。
func TestEvalCIStatus(t *testing.T) {
	ctx := context.Background()
	mk := func(p provider.Provider) *SDKCtx {
		s := NewSDKCtxStubbed(nopLogx{}, nil)
		if p != nil {
			s.RegisterProvider("gitea", p)
		}
		return s
	}

	if state, _ := mk(nil).EvalCIStatus(ctx, "gitea", "o", "r", ""); state != CIStateUnknown {
		t.Fatalf("缺 sha 应 unknown, got %q", state)
	}
	if state, _ := mk(nil).EvalCIStatus(ctx, "gitea", "o", "r", "abc"); state != CIStateUnknown {
		t.Fatalf("无 provider 应 unknown, got %q", state)
	}
	if state, _ := mk(&ciNoCapsFake{}).EvalCIStatus(ctx, "gitea", "o", "r", "abc"); state != CIStateUnknown {
		t.Fatalf("无能力应 unknown, got %q", state)
	}
	if state, _ := mk(&ciStatusFake{err: errors.New("boom")}).EvalCIStatus(ctx, "gitea", "o", "r", "abc"); state != CIStateUnknown {
		t.Fatalf("取数失败应 unknown, got %q", state)
	}

	succ := []model.CommitStatus{{State: model.CommitStatusSuccess}, {State: model.CommitStatusSuccess}}
	if state, _ := mk(&ciStatusFake{statuses: succ}).EvalCIStatus(ctx, "gitea", "o", "r", "abc"); state != CIStateSuccess {
		t.Fatalf("全 success 应 success, got %q", state)
	}
	pend := []model.CommitStatus{{State: model.CommitStatusPending}}
	if state, _ := mk(&ciStatusFake{statuses: pend}).EvalCIStatus(ctx, "gitea", "o", "r", "abc"); state != CIStatePending {
		t.Fatalf("pending 应 pending, got %q", state)
	}
	bad := []model.CommitStatus{{State: model.CommitStatusSuccess}, {State: model.CommitStatusFailure}}
	if state, _ := mk(&ciStatusFake{statuses: bad}).EvalCIStatus(ctx, "gitea", "o", "r", "abc"); state != CIStateFailure {
		t.Fatalf("含 failure 应 failure（取最坏）, got %q", state)
	}
}

// TestListCRsGitcodeBackfillsHeadSHA 轮询源补齐（2026-12-05 审计）：
// SDK gitcode 适配器 ListCRs 不返回 head，poller 会静默零建任务；ListCRs
// 包装必须逐条 GetCR 回填（GetCR 内的 gitcodeHeadSHA 兜底）。
func TestListCRsGitcodeBackfillsHeadSHA(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/repos/o/r/pulls/1" {
			_, _ = w.Write([]byte(`{"head":{"sha":"sha-backfilled"}}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	f := &capsFake{
		cr: &model.ChangeRequest{Number: "1"}, // GetCR 返回 head 空 → 触发 platform 兜底
		crs: []*model.ChangeRequest{
			{Number: "1"},                  // 待回填
			{Number: "2", HeadSHA: "sha2"}, // 已有 head：不得覆盖
		},
	}
	s := NewSDKCtxStubbed(nopLogx{}, map[string]provider.Provider{"gitcode": f})
	s.platformBase = func(string) (string, bool) { return srv.URL, false }
	s.rawTokenFor = func(string) string { return "tok" }

	items, _, err := s.ListCRs(context.Background(), "gitcode", provider.ListCROptions{Owner: "o", Repo: "r"})
	if err != nil || len(items) != 2 {
		t.Fatalf("ListCRs = %v err=%v", items, err)
	}
	if items[0].HeadSHA != "sha-backfilled" {
		t.Fatalf("gitcode 空 head 应回填, got %q", items[0].HeadSHA)
	}
	if items[1].HeadSHA != "sha2" {
		t.Fatalf("已有 head 不应被覆盖, got %q", items[1].HeadSHA)
	}

	// 非 gitcode 平台不做逐条回填（避免无谓 N+1）。用独立 fake：上面的
	// 对象已被回填写入，复用会让断言失真。
	ghFake := &capsFake{crs: []*model.ChangeRequest{{Number: "1"}}}
	gh := NewSDKCtxStubbed(nopLogx{}, map[string]provider.Provider{"github": ghFake})
	items, _, err = gh.ListCRs(context.Background(), "github", provider.ListCROptions{Owner: "o", Repo: "r"})
	if err != nil || len(items) != 1 || items[0].HeadSHA != "" {
		t.Fatalf("github 不应回填: %v err=%v", items, err)
	}
}

// TestGetCRGitcodeNilHooksNoPanic 钩子未装配时 gitcodeHeadSHA fail-soft：
// NewSDKCtxStubbed 不设 platformBase/rawTokenFor，旧实现会 nil func panic。
func TestGetCRGitcodeNilHooksNoPanic(t *testing.T) {
	f := &capsFake{cr: &model.ChangeRequest{Number: "1"}} // HeadSHA 空 → 触发兜底
	s := NewSDKCtxStubbed(nopLogx{}, map[string]provider.Provider{"gitcode": f})
	cr, err := s.GetCR(context.Background(), "gitcode", "o", "r", "1")
	if err != nil || cr == nil {
		t.Fatalf("GetCR = %+v err=%v", cr, err)
	}
	if cr.HeadSHA != "" {
		t.Fatalf("无钩子应保持空 head, got %q", cr.HeadSHA)
	}
}
