// service_feedback_test.go —— V15 误报反馈服务层：鉴权档位、仓库约束、
// 校验边界、upsert 幂等、行过滤与删除授权（HTTP 契约见 test/e2e）。
package service

import (
	"context"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yi-nology/argus/internal/config"
	"github.com/yi-nology/argus/internal/storage"
)

func newFeedbackSvc(t *testing.T) *Service {
	t.Helper()
	st, err := storage.Open(filepath.Join(t.TempDir(), "feedback.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return &Service{Store: st, Cfg: &config.Config{APIToken: "t"}, Log: testLogger{}}
}

func feedbackAdminCtx() context.Context {
	return ContextWithScope(context.Background(), "admin")
}

func validFeedbackReq() FeedbackSubmitRequest {
	return FeedbackSubmitRequest{
		Platform: "gitea", Owner: "myorg", Repo: "app", Number: "7",
		FindingFP: "fp1234567890ab", Bot: "go-expert", Harness: "correctness",
		Label: "false_positive", Note: "误报",
	}
}

func feedbackStatus(t *testing.T, status int, want int) {
	t.Helper()
	if status != want {
		t.Fatalf("status=%d（期望 %d）", status, want)
	}
}

func TestSubmitFindingFeedbackAuthzAndUpsert(t *testing.T) {
	s := newFeedbackSvc(t)
	// 无 scope（未鉴权路径）→ 403（fail-closed）
	if _, status := s.SubmitFindingFeedback(context.Background(), validFeedbackReq()); status != http.StatusForbidden {
		t.Fatalf("无 scope 提交应 403，实际 %d", status)
	}
	readCtx := ContextWithScope(context.Background(), "read")
	if _, status := s.SubmitFindingFeedback(readCtx, validFeedbackReq()); status != http.StatusForbidden {
		t.Fatalf("read 档提交应 403，实际 %d", status)
	}
	// 仓库约束外 → 403
	otherCtx := ContextWithTokenRepos(feedbackAdminCtx(), "gitea:other/*")
	if _, status := s.SubmitFindingFeedback(otherCtx, validFeedbackReq()); status != http.StatusForbidden {
		t.Fatalf("约束外提交应 403，实际 %d", status)
	}

	adminCtx := ContextWithTokenRepos(feedbackAdminCtx(), "gitea:myorg/*")
	req := validFeedbackReq()
	req.Number = ""
	data, status := s.SubmitFindingFeedback(adminCtx, req)
	feedbackStatus(t, status, http.StatusOK)
	fb, ok := data.(map[string]any)["feedback"].(FeedbackItem)
	if !ok || fb.ID == "" || fb.Label != "false_positive" || fb.Annotator == "" {
		t.Fatalf("提交返回异常: %+v", data)
	}
	// 同仓同指纹再提交：覆盖更新，id 稳定
	req2 := validFeedbackReq()
	req2.Number = ""
	req2.Label = "true_positive"
	req2.Note = "改判"
	data, status = s.SubmitFindingFeedback(adminCtx, req2)
	feedbackStatus(t, status, http.StatusOK)
	fb2 := data.(map[string]any)["feedback"].(FeedbackItem)
	if fb2.ID != fb.ID || fb2.Label != "true_positive" || fb2.Note != "改判" {
		t.Fatalf("upsert 应覆盖更新: %+v vs %+v", fb2, fb)
	}
	rows, err := s.Store.ListFindingFeedback(context.Background(), storage.FeedbackFilter{Platform: "gitea", Owner: "myorg", Repo: "app"})
	if err != nil || len(rows) != 1 {
		t.Fatalf("存储应单条: err=%v rows=%+v", err, rows)
	}
}

func TestSubmitFindingFeedbackValidation(t *testing.T) {
	s := newFeedbackSvc(t)
	ctx := feedbackAdminCtx()
	cases := map[string]func(*FeedbackSubmitRequest){
		"empty platform": func(r *FeedbackSubmitRequest) { r.Platform = " " },
		"empty owner":    func(r *FeedbackSubmitRequest) { r.Owner = "" },
		"bad repo chars": func(r *FeedbackSubmitRequest) { r.Repo = "a b?c" },
		"short fp":       func(r *FeedbackSubmitRequest) { r.FindingFP = "abc" },
		"long fp":        func(r *FeedbackSubmitRequest) { r.FindingFP = strings.Repeat("a", 65) },
		"bad number":     func(r *FeedbackSubmitRequest) { r.Number = "7a" },
		"invalid label":  func(r *FeedbackSubmitRequest) { r.Label = "bogus" },
		"empty label":    func(r *FeedbackSubmitRequest) { r.Label = "" },
		"note too long":  func(r *FeedbackSubmitRequest) { r.Note = strings.Repeat("x", feedbackMaxNoteBytes+1) },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			req := validFeedbackReq()
			mutate(&req)
			if _, status := s.SubmitFindingFeedback(ctx, req); status != http.StatusBadRequest {
				t.Fatalf("期望 400，实际 %d", status)
			}
		})
	}
}

func TestListFindingFeedbackAuthzAndRowFilter(t *testing.T) {
	s := newFeedbackSvc(t)
	ctx := feedbackAdminCtx()
	req := validFeedbackReq()
	req.Number = ""
	if _, status := s.SubmitFindingFeedback(ctx, req); status != http.StatusOK {
		t.Fatalf("seed 提交失败: %d", status)
	}
	foreign := &storage.FindingFeedback{
		Platform: "gitea", Owner: "other", Repo: "secret", FindingFP: "fp0other000001",
		Bot: "go-expert", Label: "false_positive",
	}
	if err := s.Store.UpsertFindingFeedback(context.Background(), foreign); err != nil {
		t.Fatal(err)
	}

	// 仓坐标不完整 → 400；非法 label → 400
	if _, status := s.ListFindingFeedback(ctx, FeedbackListRequest{Platform: "gitea", Owner: "myorg"}); status != http.StatusBadRequest {
		t.Fatalf("不完整仓坐标应 400，实际 %d", status)
	}
	if _, status := s.ListFindingFeedback(ctx, FeedbackListRequest{Label: "bogus"}); status != http.StatusBadRequest {
		t.Fatalf("非法 label 应 400，实际 %d", status)
	}
	// 约束外仓坐标 → 403
	restricted := ContextWithTokenRepos(feedbackAdminCtx(), "gitea:myorg/*")
	if _, status := s.ListFindingFeedback(restricted, FeedbackListRequest{Platform: "gitea", Owner: "other", Repo: "secret"}); status != http.StatusForbidden {
		t.Fatalf("约束外仓坐标应 403，实际 %d", status)
	}
	// 约束内仓坐标 → 200 仅本仓
	data, status := s.ListFindingFeedback(restricted, FeedbackListRequest{Platform: "gitea", Owner: "myorg", Repo: "app"})
	feedbackStatus(t, status, http.StatusOK)
	out, ok := data.(FeedbackListData)
	if !ok || out.Total != 1 || len(out.Items) != 1 || out.Items[0].FindingFP != "fp1234567890ab" {
		t.Fatalf("本仓列表不符: %+v", data)
	}
	// 无仓坐标 + 仓库约束 → 行过滤剔除约束外行
	data, status = s.ListFindingFeedback(restricted, FeedbackListRequest{})
	feedbackStatus(t, status, http.StatusOK)
	out = data.(FeedbackListData)
	if out.Total != 1 || out.Items[0].Owner != "myorg" {
		t.Fatalf("行过滤应剔除约束外行: %+v", out)
	}
}

func TestDeleteFindingFeedbackAuthz(t *testing.T) {
	s := newFeedbackSvc(t)
	ctx := feedbackAdminCtx()
	req := validFeedbackReq()
	req.Number = ""
	data, status := s.SubmitFindingFeedback(ctx, req)
	feedbackStatus(t, status, http.StatusOK)
	id := data.(map[string]any)["feedback"].(FeedbackItem).ID

	// read 档 → 403；不存在 → 404；空 id → 400
	readCtx := ContextWithScope(context.Background(), "read")
	if _, status := s.DeleteFindingFeedback(readCtx, id); status != http.StatusForbidden {
		t.Fatalf("read 档删除应 403，实际 %d", status)
	}
	if _, status := s.DeleteFindingFeedback(ctx, "fb-nonexistent"); status != http.StatusNotFound {
		t.Fatalf("不存在删除应 404，实际 %d", status)
	}
	if _, status := s.DeleteFindingFeedback(ctx, " "); status != http.StatusBadRequest {
		t.Fatalf("空 id 应 400，实际 %d", status)
	}
	// 约束外 token → 403（条目仓库判定）
	otherCtx := ContextWithTokenRepos(feedbackAdminCtx(), "gitea:other/*")
	if _, status := s.DeleteFindingFeedback(otherCtx, id); status != http.StatusForbidden {
		t.Fatalf("约束外删除应 403，实际 %d", status)
	}
	// 正常删除 → 200；再删 → 404
	data, status = s.DeleteFindingFeedback(ctx, id)
	feedbackStatus(t, status, http.StatusOK)
	if m, ok := data.(map[string]any); !ok || m["deleted"] != true {
		t.Fatalf("删除返回异常: %+v", data)
	}
	if _, status := s.DeleteFindingFeedback(ctx, id); status != http.StatusNotFound {
		t.Fatalf("重复删除应 404，实际 %d", status)
	}
}
