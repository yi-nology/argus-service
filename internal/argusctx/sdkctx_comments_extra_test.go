package argusctx

// 平台调用包装面测试（GetCR/CreateCR/diff/评论/评审/协作者）：用能力打桩验证
// 路由优先级、降级链、选项透传与 PII 出站改写——全部本地假实现，无网络。

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/yi-nology/go-git-platform/model"
	"github.com/yi-nology/go-git-platform/provider"
)

func TestListIssueCommentsPrefersNotesThenFallsBack(t *testing.T) {
	f := &capsFake{comments: []*model.IssueComment{{ID: 11}}}
	s := capsStub(f)
	got, err := s.ListIssueComments(context.Background(), "gitlab", "o", "r", "1")
	if err != nil || len(got) != 1 || got[0].ID != 11 {
		t.Fatalf("NoteManager 主路失败: %+v %v", got, err)
	}
	if f.listNotesN != 1 || f.listCommentsN != 0 {
		t.Fatalf("主路命中不应回退: notes=%d issues=%d", f.listNotesN, f.listCommentsN)
	}

	f2 := &capsFake{comments: []*model.IssueComment{{ID: 22}}, listNotesErr: errors.New("notes 404")}
	s2 := capsStub(f2)
	got, err = s2.ListIssueComments(context.Background(), "gitlab", "o", "r", "1")
	if err != nil || len(got) != 1 || got[0].ID != 22 {
		t.Fatalf("NoteManager 失败应回退 IssueManager: %+v %v", got, err)
	}
	if f2.listNotesN != 1 || f2.listCommentsN != 1 {
		t.Fatalf("回退计数错: notes=%d issues=%d", f2.listNotesN, f2.listCommentsN)
	}
}

func TestCreateIssueCommentRoutesAndMasksPII(t *testing.T) {
	withPIIPolicy(t, true)
	f := &capsFake{noteID: "123"}
	s := capsStub(f)
	got, err := s.CreateIssueComment(context.Background(), "gitlab", "o", "r", "1", "联系 13812345678")
	if err != nil || got.ID != 123 {
		t.Fatalf("CreateNote 主路失败: %+v %v", got, err)
	}
	if strings.Contains(f.lastNoteBody, "13812345678") || !strings.Contains(f.lastNoteBody, piiMaskNote) {
		t.Fatalf("出站正文未脱敏: %q", f.lastNoteBody)
	}
	if f.createCommentN != 0 {
		t.Fatal("主路成功不应回退 IssueManager")
	}

	// note ID 不可解析（GitCode 32 位 hex）：合成稳定正 int64 锚点，仍返回评论。
	const hexNoteID = "c2257dbbc4f7a0e9c2257dbbc4f7a0e9"
	f2 := &capsFake{noteID: hexNoteID}
	got, err = capsStub(f2).CreateIssueComment(context.Background(), "gitlab", "o", "r", "1", "body")
	if err != nil || got.ID <= 0 {
		t.Fatalf("不可解析 note id 应合成正锚点: %+v %v", got, err)
	}
	if want := noteID64(hexNoteID); got.ID != want {
		t.Fatalf("合成锚点不稳定: got %d want %d", got.ID, want)
	}

	// CreateNote 失败 → IssueManager 回退。
	f3 := &capsFake{createNoteErr: errors.New("notes api 500")}
	got, err = capsStub(f3).CreateIssueComment(context.Background(), "github", "o", "r", "1", "body")
	if err != nil || got.ID != 99 || f3.createCommentN != 1 {
		t.Fatalf("CreateNote 失败应回退 IssueManager: %+v %v (n=%d)", got, err, f3.createCommentN)
	}
}

func TestUpdateIssueCommentRouting(t *testing.T) {
	ctx := context.Background()

	// 1) NoteManager 命中。
	f := &capsFake{}
	if got, err := capsStub(f).UpdateIssueComment(ctx, "gitlab", "o", "r", "1", 5, "b"); err != nil || got.ID != 1 {
		t.Fatalf("UpdateNote 主路: %+v %v", got, err)
	}
	if f.updateNoteN != 1 || f.updateCommentN != 0 {
		t.Fatalf("主路命中不应回退: note=%d issue=%d", f.updateNoteN, f.updateCommentN)
	}

	// 2) NoteManager 失败 → IssueManager 命中。
	f2 := &capsFake{updateNoteErr: errors.New("no notes")}
	if _, err := capsStub(f2).UpdateIssueComment(ctx, "github", "o", "r", "1", 5, "b"); err != nil {
		t.Fatalf("IssueManager 回退失败: %v", err)
	}
	if f2.updateNoteN != 1 || f2.updateCommentN != 1 {
		t.Fatalf("回退计数错: note=%d issue=%d", f2.updateNoteN, f2.updateCommentN)
	}

	// 3) 两路皆败 → DiffManager 原子换新（CreateNote + DeleteNote 旧 ID）。
	f3 := &capsFake{
		updateNoteErr: errors.New("no notes"), updateCommentErr: errors.New("no edit"),
		noteID: "77",
	}
	got, err := capsStub(f3).UpdateIssueComment(ctx, "gitlab", "o", "r", "1", 5, "b")
	if err != nil || got.ID != 77 {
		t.Fatalf("换新兜底失败: %+v %v", got, err)
	}
	if f3.createNoteN != 1 || f3.deleteNoteN != 1 {
		t.Fatalf("换新应 CreateNote+DeleteNote: create=%d delete=%d", f3.createNoteN, f3.deleteNoteN)
	}
	if f3.lastDeletedNoteID != strconv.Itoa(5) {
		t.Fatalf("删除的旧 note ID = %q, want 5", f3.lastDeletedNoteID)
	}

	// 4) 换新时新 note ID 不可解析 → 同样合成稳定正锚点（不得留 0 触发 poster 缺 id）。
	f4 := &capsFake{
		updateNoteErr: errors.New("no notes"), updateCommentErr: errors.New("no edit"),
		noteID: "abc",
	}
	got, err = capsStub(f4).UpdateIssueComment(ctx, "gitlab", "o", "r", "1", 5, "b")
	if err != nil || got.ID <= 0 {
		t.Fatalf("不可解析新 note id 应合成正锚点: %+v %v", got, err)
	}
	if want := noteID64("abc"); got.ID != want {
		t.Fatalf("换新合成锚点不稳定: got %d want %d", got.ID, want)
	}

	// 5) 换新 CreateNote 也失败 → 返回原 IssueManager 错误。
	f5 := &capsFake{
		updateNoteErr: errors.New("no notes"), updateCommentErr: errors.New("no edit"),
		createNoteErr: errors.New("create failed"),
	}
	_, err = capsStub(f5).UpdateIssueComment(ctx, "gitlab", "o", "r", "1", 5, "b")
	if err == nil || !strings.Contains(err.Error(), "no edit") {
		t.Fatalf("换新失败应返回原编辑错误, got %v", err)
	}

	// 6) 换新 DeleteNote 失败只告警，仍返回新评论。
	f6 := &capsFake{
		updateNoteErr: errors.New("no notes"), updateCommentErr: errors.New("no edit"),
		noteID: "88", deleteNoteErr: errors.New("delete failed"),
	}
	got, err = capsStub(f6).UpdateIssueComment(ctx, "gitlab", "o", "r", "1", 5, "b")
	if err != nil || got.ID != 88 {
		t.Fatalf("DeleteNote 失败不应阻断换新: %+v %v", got, err)
	}
}

func TestDeleteIssueCommentRouting(t *testing.T) {
	ctx := context.Background()
	f := &capsFake{}
	if err := capsStub(f).DeleteIssueComment(ctx, "github", "o", "r", "1", 5); err != nil {
		t.Fatalf("IssueManager 主路: %v", err)
	}
	if f.deleteCommentN != 1 || f.deleteNoteN != 0 {
		t.Fatalf("主路命中不应回退: issue=%d note=%d", f.deleteCommentN, f.deleteNoteN)
	}

	f2 := &capsFake{deleteIssueErr: errors.New("no delete")}
	if err := capsStub(f2).DeleteIssueComment(ctx, "gitlab", "o", "r", "1", 6); err != nil {
		t.Fatalf("DiffManager 兜底: %v", err)
	}
	if f2.deleteNoteN != 1 || f2.lastDeletedNoteID != strconv.Itoa(6) {
		t.Fatalf("兜底删除参数错: n=%d id=%q", f2.deleteNoteN, f2.lastDeletedNoteID)
	}

	f3 := &capsFake{deleteIssueErr: errors.New("no delete"), deleteNoteErr: errors.New("no note")}
	if err := capsStub(f3).DeleteIssueComment(ctx, "gitlab", "o", "r", "1", 7); err == nil {
		t.Fatal("两路皆败应返回错误")
	}
}

// GitCode 创建评论返回的 hex 是 discussion_id，需反查列表里的数字 ID：
// 数字 ID 才能被更新/删除端点使用，避免每次重跑都新建重复总结评论。
func TestGitcodeCommentIDResolvesDiscussionID(t *testing.T) {
	const hexID = "c2257dbb32e8a1b2c3d4e5f60718293a"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/repos/o/r/pulls/1/comments":
			_, _ = w.Write([]byte(`[{"id":206934576,"discussion_id":"` + hexID + `"}]`))
		case r.Method == http.MethodPatch && r.URL.Path == "/repos/o/r/pulls/comments/111":
			_, _ = w.Write([]byte(`{"id":111}`))
		case r.Method == http.MethodDelete && r.URL.Path == "/repos/o/r/pulls/comments/112":
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	s := NewSDKCtxStubbed(nopLogx{}, nil)
	s.platformBase = func(string) (string, bool) { return srv.URL, false }
	s.rawTokenFor = func(string) string { return "tok" }

	if got := gitcodeCommentID(s, context.Background(), "o", "r", "1", hexID); got != 206934576 {
		t.Fatalf("discussion_id 反查数字 ID = %d, want 206934576", got)
	}
	if got := gitcodeCommentID(s, context.Background(), "o", "r", "1", "not-there"); got != 0 {
		t.Fatalf("未命中应返回 0, got %d", got)
	}

	// 更新/删除必须走 /pulls/comments/{id}（issues 路径对 PR note 报 Note type 不符）。
	if got, err := s.UpdateIssueComment(context.Background(), "gitcode", "o", "r", "1", 111, "new body"); err != nil || got.ID != 111 {
		t.Fatalf("GitCode 更新应走 pulls 注释端点: %+v %v", got, err)
	}
	if err := s.DeleteIssueComment(context.Background(), "gitcode", "o", "r", "1", 112); err != nil {
		t.Fatalf("GitCode 删除应走 pulls 注释端点: %v", err)
	}

	// 创建路径：GitCode hex → 数字 ID（而非合成锚点）。
	f := &capsFake{noteID: hexID}
	s2 := NewSDKCtxStubbed(nopLogx{}, map[string]provider.Provider{"gitcode": f})
	s2.platformBase = func(string) (string, bool) { return srv.URL, false }
	s2.rawTokenFor = func(string) string { return "tok" }
	got, err := s2.CreateIssueComment(context.Background(), "gitcode", "o", "r", "1", "body")
	if err != nil || got.ID != 206934576 {
		t.Fatalf("GitCode 创建评论应反查数字 ID: %+v %v", got, err)
	}
}

func TestCreateReviewMasksPIIAndDelegates(t *testing.T) {
	withPIIPolicy(t, true)
	f := &capsFake{}
	opts := provider.CreateReviewOptions{
		Body:     "总结 手机 13812345678",
		Comments: []model.ReviewComment{{Path: "a.go", Body: "证件 " + validResidentID()}},
	}
	if _, err := capsStub(f).CreateReview(context.Background(), "github", "o", "r", "1", opts); err != nil {
		t.Fatalf("CreateReview: %v", err)
	}
	if f.createReviewN != 1 {
		t.Fatal("未调用 ReviewManager")
	}
	if strings.Contains(f.lastReviewOpts.Body, "13812345678") || !strings.Contains(f.lastReviewOpts.Body, piiMaskNote) {
		t.Fatalf("总评未脱敏: %q", f.lastReviewOpts.Body)
	}
	if strings.Contains(f.lastReviewOpts.Comments[0].Body, validResidentID()) {
		t.Fatalf("行内评论未脱敏: %q", f.lastReviewOpts.Comments[0].Body)
	}
}

// bareFake 只实现 Provider（不含可选能力接口）：验证 unsupportedErr 路径。
type bareFake struct{ provider.Provider }

func TestUnsupportedCapabilities(t *testing.T) {
	s := NewSDKCtxStubbed(nopLogx{}, map[string]provider.Provider{"gitea": bareFake{}})
	ctx := context.Background()

	if _, err := s.GetIssue(ctx, "gitea", "o", "r", "1"); err == nil ||
		!strings.Contains(err.Error(), "不支持 IssueManager") {
		t.Fatalf("GetIssue 应 unsupported, got %v", err)
	}
	if _, err := s.ListCollaborators(ctx, "gitea", "o", "r"); err == nil ||
		!strings.Contains(err.Error(), "不支持 CollaboratorManager") {
		t.Fatalf("ListCollaborators 应 unsupported, got %v", err)
	}
	if err := s.AddIssueCommentReaction(ctx, "gitea", "o", "r", 1, "eyes"); err == nil ||
		!strings.Contains(err.Error(), "不支持 ReactionManager") {
		t.Fatalf("Reaction 应 unsupported, got %v", err)
	}
	if _, err := s.CreateReview(ctx, "gitea", "o", "r", "1", provider.CreateReviewOptions{}); err == nil ||
		!strings.Contains(err.Error(), "不支持 ReviewManager") {
		t.Fatalf("CreateReview 应 unsupported, got %v", err)
	}
	if _, err := s.ListReviews(ctx, "gitea", "o", "r", "1"); err == nil ||
		!strings.Contains(err.Error(), "不支持 ReviewManager") {
		t.Fatalf("ListReviews 应 unsupported, got %v", err)
	}
	if _, err := s.GetCR(ctx, "unknown", "o", "r", "1"); err == nil {
		t.Fatal("未配置平台应报错")
	}
	if _, _, err := s.ListCRs(ctx, "unknown", provider.ListCROptions{}); err == nil {
		t.Fatal("未配置平台 ListCRs 应报错")
	}
	// ListIssueComments：NoteManager 与 IssueManager 均缺失 → unsupported。
	if _, err := s.ListIssueComments(ctx, "gitea", "o", "r", "1"); err == nil ||
		!strings.Contains(err.Error(), "不支持 IssueManager") {
		t.Fatalf("无评论能力应 unsupported, got %v", err)
	}
	// DeleteIssueComment 的能力组合由 capsFake 覆盖（bareFake 的 DiffManager
	// 来自内嵌 nil 接口，调用会 panic——不作为兜底路径的测试对象）。
}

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
