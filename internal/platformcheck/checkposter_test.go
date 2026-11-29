// checkposter_test.go —— G2 检查面投递的判定单测：结论映射、降级链、
// GitHub 请求载荷（含注解级别/分批）。
package platformcheck

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/yi-nology/go-git-platform/model"
	"github.com/yi-nology/go-git-platform/provider"

	"github.com/yi-nology/argus/internal/domain"
	"github.com/yi-nology/argus/internal/plugin"
)

type fakeChecks struct {
	err error
	got []CheckRun
	id  int64
}

func (f *fakeChecks) CreateCheckRun(_ context.Context, _, _ string, run CheckRun) (int64, error) {
	if f.err != nil {
		return 0, f.err
	}
	f.got = append(f.got, run)
	if f.id != 0 {
		return f.id, nil
	}
	return 42, nil
}

type fakeStatus struct {
	err error
	got []provider.CommitStatusOptions
}

func (f *fakeStatus) CreateCommitStatus(_ context.Context, _, _, _ string, opts provider.CommitStatusOptions) error {
	if f.err != nil {
		return f.err
	}
	f.got = append(f.got, opts)
	return nil
}

func testPR() plugin.PRContext {
	return plugin.PRContext{Platform: "github", Owner: "acme", Repo: "app", Number: "7", HeadSHA: "head-1"}
}

// TestConclusionFor check run 级别映射：verdict → conclusion（词表常量，不手抄）。
func TestConclusionFor(t *testing.T) {
	p := &Poster{}
	cases := []struct {
		verdict string
		want    string
	}{
		{VerdictApprove, ConclusionSuccess},
		{VerdictComment, ConclusionNeutral},
		{VerdictRequestChanges, ConclusionFailure},
		{"weird-verdict", ConclusionNeutral}, // 词表外不拦合并
	}
	for _, c := range cases {
		if got := p.conclusionFor(c.verdict); got != c.want {
			t.Errorf("conclusionFor(%q) = %q, want %q", c.verdict, got, c.want)
		}
	}
}

// TestAnnotationLevelFor severity → annotation level 映射。
func TestAnnotationLevelFor(t *testing.T) {
	cases := []struct {
		sev  string
		want string
	}{
		{domain.SeverityCritical, AnnotationFailure},
		{domain.SeverityHigh, AnnotationFailure},
		{domain.SeverityMedium, AnnotationWarning},
		{domain.SeverityLow, AnnotationNotice},
		{"", AnnotationNotice},
	}
	for _, c := range cases {
		if got := annotationLevelFor(c.sev); got != c.want {
			t.Errorf("annotationLevelFor(%q) = %q, want %q", c.sev, got, c.want)
		}
	}
}

// TestPostReviewCheck_DegradationChain 三级降级链：
// Checks 成功停一级；Checks 败退 commit status；两败/皆空退 comments-only（无错误）。
func TestPostReviewCheck_DegradationChain(t *testing.T) {
	findings := []domain.Finding{{File: "a.go", Line: 3, Severity: domain.SeverityHigh, Comment: "err 未处理"}}
	ctx := context.Background()

	t.Run("checks_ok", func(t *testing.T) {
		ck, st := &fakeChecks{id: 7}, &fakeStatus{}
		p := &Poster{Checks: ck, Status: st}
		d, err := p.PostReviewCheck(ctx, testPR(), VerdictComment, findings, "https://x/tasks/t1")
		if err != nil || d != DeliveryCheckRun {
			t.Fatalf("got (%v,%v), want (check_run,nil)", d, err)
		}
		if len(st.got) != 0 {
			t.Fatalf("checks 成功时不该写 commit status: %+v", st.got)
		}
		if len(ck.got) != 1 || ck.got[0].Conclusion != ConclusionNeutral {
			t.Fatalf("check run 载荷不对: %+v", ck.got)
		}
	})

	t.Run("checks_fail_degrade_status", func(t *testing.T) {
		ck, st := &fakeChecks{err: errors.New("boom")}, &fakeStatus{}
		p := &Poster{Checks: ck, Status: st}
		d, err := p.PostReviewCheck(ctx, testPR(), VerdictRequestChanges, findings, "https://x/tasks/t1")
		if err != nil || d != DeliveryCommitStatus {
			t.Fatalf("got (%v,%v), want (commit_status,nil)", d, err)
		}
		if len(st.got) != 1 {
			t.Fatalf("应降级写一次 commit status: %+v", st.got)
		}
		if st.got[0].State != string(model.CommitStatusFailure) {
			t.Fatalf("request_changes 应落 failure, got %q", st.got[0].State)
		}
		if st.got[0].TargetURL != "https://x/tasks/t1" || st.got[0].Context != CheckName {
			t.Fatalf("commit status 目标 URL/context 不对: %+v", st.got[0])
		}
	})

	t.Run("both_fail_comments_only", func(t *testing.T) {
		p := &Poster{Checks: &fakeChecks{err: errors.New("boom")}, Status: &fakeStatus{err: errors.New("boom2")}}
		d, err := p.PostReviewCheck(ctx, testPR(), VerdictApprove, findings, "https://x/tasks/t1")
		if err != nil || d != DeliveryCommentsOnly {
			t.Fatalf("got (%v,%v), want (comments_only,nil)", d, err)
		}
	})

	t.Run("unwired_comments_only", func(t *testing.T) {
		p := &Poster{}
		d, err := p.PostReviewCheck(ctx, testPR(), VerdictApprove, nil, "")
		if err != nil || d != DeliveryCommentsOnly {
			t.Fatalf("got (%v,%v), want (comments_only,nil)", d, err)
		}
	})

	t.Run("status_only", func(t *testing.T) {
		st := &fakeStatus{}
		p := &Poster{Status: st}
		d, err := p.PostReviewCheck(ctx, testPR(), VerdictApprove, nil, "https://x/tasks/t1")
		if err != nil || d != DeliveryCommitStatus {
			t.Fatalf("got (%v,%v), want (commit_status,nil)", d, err)
		}
		if st.got[0].State != string(model.CommitStatusSuccess) {
			t.Fatalf("approve 应落 success, got %q", st.got[0].State)
		}
	})
}

// TestGitHubChecks_Payload GitHub 载荷契约：conclusion/details_url/annotation
// 字段名与级别映射、>50 条注解分批补挂。
func TestGitHubChecks_Payload(t *testing.T) {
	type seen struct {
		method string
		path   string
		body   ghCheckRunRequest
	}
	var calls []seen
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body ghCheckRunRequest
		_ = json.NewDecoder(r.Body).Decode(&body)
		calls = append(calls, seen{method: r.Method, path: r.URL.Path, body: body})
		if r.Header.Get("Authorization") != "Bearer tok" {
			t.Errorf("缺 Bearer 鉴权: %q", r.Header.Get("Authorization"))
		}
		if r.Method == http.MethodPost {
			_ = json.NewEncoder(w).Encode(map[string]int64{"id": 99})
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	// 51 条注解 → 50 + 1 两批（create 承载第一批，PATCH 补第二批）。
	var anns []Annotation
	for i := 1; i <= 51; i++ {
		anns = append(anns, Annotation{Path: "a.go", Line: i, Severity: domain.SeverityHigh,
			Title: "t", Message: "m"})
	}
	run := CheckRun{
		Name: CheckName, HeadSHA: "head-1", DetailsURL: "https://x/tasks/t1",
		Conclusion: ConclusionFailure, Title: "T", Summary: "S", Annotations: anns,
	}
	g := &GitHubChecks{
		Token:   func(context.Context) string { return "tok" },
		APIBase: srv.URL,
	}
	id, err := g.CreateCheckRun(context.Background(), "acme", "app", run)
	if err != nil {
		t.Fatal(err)
	}
	if id != 99 {
		t.Fatalf("check_run_id = %d, want 99", id)
	}
	if len(calls) != 2 {
		t.Fatalf("应有 create+update 两次调用, got %d", len(calls))
	}
	first := calls[0]
	if first.method != http.MethodPost || !strings.HasSuffix(first.path, "/repos/acme/app/check-runs") {
		t.Fatalf("create 路径/方法不对: %s %s", first.method, first.path)
	}
	b := first.body
	if b.Name != CheckName || b.HeadSHA != "head-1" || b.Conclusion != ConclusionFailure ||
		b.DetailsURL != "https://x/tasks/t1" || b.Status != "completed" {
		t.Fatalf("create 载荷不对: %+v", b)
	}
	if len(b.Output.Annotations) != 50 {
		t.Fatalf("第一批注解 = %d, want 50", len(b.Output.Annotations))
	}
	a0 := b.Output.Annotations[0]
	if a0.Path != "a.go" || a0.StartLine != 1 || a0.EndLine != 1 || a0.AnnotationLevel != AnnotationFailure {
		t.Fatalf("注解映射不对: %+v", a0)
	}
	second := calls[1]
	if second.method != http.MethodPatch || !strings.Contains(second.path, "/check-runs/99") {
		t.Fatalf("update 路径/方法不对: %s %s", second.method, second.path)
	}
	if len(second.body.Output.Annotations) != 1 || second.body.Output.Annotations[0].StartLine != 51 {
		t.Fatalf("第二批注解不对: %+v", second.body.Output.Annotations)
	}
}

// TestGitHubChecks_NoToken 无 token 明确失败（弹回降级链），不静默假成功。
func TestGitHubChecks_NoToken(t *testing.T) {
	g := &GitHubChecks{APIBase: "http://127.0.0.1:0"}
	if _, err := g.CreateCheckRun(context.Background(), "a", "b", CheckRun{}); err == nil {
		t.Fatal("空 token 应失败")
	}
}

// TestPostReviewCheck_PlatformGuard 平台判据（实测缺陷回归钉）：Checks 面是
// GitHub 裸 HTTP——gitea/gitlab 不得打 GitHub Checks（此前无判据，越面打一轮
// 再降级），直接落 Status 面/评论面。
func TestPostReviewCheck_PlatformGuard(t *testing.T) {
	ctx := context.Background()
	ck, st := &fakeChecks{id: 7}, &fakeStatus{}
	p := &Poster{Checks: ck, Status: st}
	pr := testPR()
	pr.Platform = "gitea"
	d, err := p.PostReviewCheck(ctx, pr, VerdictComment,
		[]domain.Finding{{File: "a.go", Line: 1, Severity: domain.SeverityLow, Comment: "x"}}, "https://x/t")
	if err != nil {
		t.Fatal(err)
	}
	if len(ck.got) != 0 {
		t.Fatalf("gitea 平台不得打 GitHub Checks 面: %+v", ck.got)
	}
	if d != DeliveryCommitStatus || len(st.got) != 1 {
		t.Fatalf("应直接落 commit status: d=%v st=%+v", d, st.got)
	}
}
