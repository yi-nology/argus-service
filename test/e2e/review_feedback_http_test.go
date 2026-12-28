// review_feedback_http_test.go —— V15 误报反馈闭环 HTTP 契约：鉴权矩阵
// （401/403 / read 档写拒 / admin 档写放行 / 仓库约束）、upsert 覆盖、查询过滤、
// 删除与输入校验（手挂路由 /feedback，见 service_feedback_routes.go）。
package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/yi-nology/argus/internal/storage"
)

type feedbackHTTPEnvelope struct {
	Code int `json:"code"`
	Data struct {
		Feedback struct {
			ID        string `json:"id"`
			Label     string `json:"label"`
			Note      string `json:"note"`
			Annotator string `json:"annotator"`
			FindingFP string `json:"finding_fp"`
		} `json:"feedback"`
		Total int `json:"total"`
		Items []struct {
			ID        string `json:"id"`
			FindingFP string `json:"finding_fp"`
			Label     string `json:"label"`
		} `json:"items"`
		Deleted bool   `json:"deleted"`
		ID      string `json:"id"`
	} `json:"data"`
}

func feedbackBody(platform, owner, repo, fp, label, note string) string {
	return fmt.Sprintf(`{"platform":%q,"owner":%q,"repo":%q,"number":"7","finding_fp":%q,"bot":"go-expert","harness":"correctness","label":%q,"note":%q}`,
		platform, owner, repo, fp, label, note)
}

func feedbackDecode(t *testing.T, body string) feedbackHTTPEnvelope {
	t.Helper()
	var env feedbackHTTPEnvelope
	if err := json.Unmarshal([]byte(body), &env); err != nil {
		t.Fatalf("响应非 JSON 信封: %v body=%s", err, body)
	}
	return env
}

func TestReviewFeedbackHTTPContract(t *testing.T) {
	s := newStack(t, stackOpts{apiTokens: "tok-r:read@gitea:myorg/*,tok-a:admin@gitea:myorg/*"})
	const fp = "fp1234567890ab"

	// ① 匿名 / 无效 token 一律 401（三个方法均挂 BearerMiddleware）
	for _, tc := range []struct{ method, path, body string }{
		{http.MethodPost, "/feedback", feedbackBody("gitea", "myorg", "app", fp, "false_positive", "")},
		{http.MethodGet, "/feedback?platform=gitea&owner=myorg&repo=app", ""},
		{http.MethodDelete, "/feedback/fb-unknown", ""},
	} {
		if code, body := authzDo(t, s, tc.method, tc.path, "anonymous-bad-token", tc.body); code != http.StatusUnauthorized {
			t.Fatalf("%s %s 匿名 = %d body=%s（期望 401）", tc.method, tc.path, code, body)
		}
	}

	// ② read 档 token 提交 → 403（写面收口 admin）
	if code, body := authzDo(t, s, http.MethodPost, "/feedback", "tok-r", feedbackBody("gitea", "myorg", "app", fp, "false_positive", "")); code != http.StatusForbidden {
		t.Fatalf("read token 提交 = %d body=%s（期望 403）", code, body)
	}

	// ③ admin 档（仓库约束内）提交 → 200
	code, body := authzDo(t, s, http.MethodPost, "/feedback", "tok-a", feedbackBody("gitea", "myorg", "app", fp, "false_positive", "误报"))
	if code != http.StatusOK {
		t.Fatalf("提交 = %d body=%s", code, body)
	}
	env := feedbackDecode(t, body)
	id := env.Data.Feedback.ID
	if id == "" || env.Data.Feedback.Label != "false_positive" || env.Data.Feedback.Annotator == "" {
		t.Fatalf("提交响应异常: %s", body)
	}

	// ④ 同仓同指纹再提交 = 覆盖更新（id 稳定，label/note 更新）
	code, body = authzDo(t, s, http.MethodPost, "/feedback", "e2e-token", feedbackBody("gitea", "myorg", "app", fp, "true_positive", "其实是真问题"))
	if code != http.StatusOK {
		t.Fatalf("重复提交 = %d body=%s", code, body)
	}
	env = feedbackDecode(t, body)
	if env.Data.Feedback.ID != id || env.Data.Feedback.Label != "true_positive" ||
		env.Data.Feedback.Note != "其实是真问题" {
		t.Fatalf("upsert 应覆盖更新且 id 稳定: %s", body)
	}

	// ⑤ read 档列表（仓坐标在约束内）→ 200 单条
	code, body = authzDo(t, s, http.MethodGet, "/feedback?platform=gitea&owner=myorg&repo=app", "tok-r", "")
	if code != http.StatusOK {
		t.Fatalf("列表 = %d body=%s", code, body)
	}
	env = feedbackDecode(t, body)
	if env.Data.Total != 1 || len(env.Data.Items) != 1 || env.Data.Items[0].FindingFP != fp ||
		env.Data.Items[0].Label != "true_positive" {
		t.Fatalf("列表条目不符: %s", body)
	}
	// label 过滤不匹配 → 空
	code, body = authzDo(t, s, http.MethodGet, "/feedback?platform=gitea&owner=myorg&repo=app&label=false_positive", "tok-r", "")
	if code != http.StatusOK || feedbackDecode(t, body).Data.Total != 0 {
		t.Fatalf("label 过滤不符: code=%d body=%s", code, body)
	}

	// ⑥ 跨仓读写 → 403（仓库约束单点判定 Authorize）
	if code, _ := authzDo(t, s, http.MethodGet, "/feedback?platform=gitea&owner=other&repo=secret", "tok-r", ""); code != http.StatusForbidden {
		t.Fatalf("跨仓读 = %d（期望 403）", code)
	}
	if code, _ := authzDo(t, s, http.MethodPost, "/feedback", "tok-a",
		feedbackBody("gitea", "other", "secret", "fp000000000001", "false_positive", "")); code != http.StatusForbidden {
		t.Fatalf("跨仓写 = %d（期望 403）", code)
	}

	// ⑦ 输入校验 → 400（坏 JSON / 非法 label / 指纹过短 / 仓坐标不完整）
	if code, _ := authzDo(t, s, http.MethodPost, "/feedback", "tok-a", `{"label":`); code != http.StatusBadRequest {
		t.Fatalf("坏 JSON = %d（期望 400）", code)
	}
	if code, _ := authzDo(t, s, http.MethodPost, "/feedback", "tok-a",
		feedbackBody("gitea", "myorg", "app", "fp1234567890ab", "bogus", "")); code != http.StatusBadRequest {
		t.Fatalf("非法 label = %d（期望 400）", code)
	}
	if code, _ := authzDo(t, s, http.MethodPost, "/feedback", "tok-a",
		feedbackBody("gitea", "myorg", "app", "abc", "false_positive", "")); code != http.StatusBadRequest {
		t.Fatalf("指纹过短 = %d（期望 400）", code)
	}
	if code, _ := authzDo(t, s, http.MethodGet, "/feedback?platform=gitea&owner=myorg", "tok-r", ""); code != http.StatusBadRequest {
		t.Fatalf("仓坐标不完整 = %d（期望 400）", code)
	}
	if code, _ := authzDo(t, s, http.MethodGet, "/feedback?label=bogus", "tok-r", ""); code != http.StatusBadRequest {
		t.Fatalf("非法 label 查询 = %d（期望 400）", code)
	}

	// ⑧ 删除：read 档 403；跨仓条目 admin 403（条目仓库判定）；本仓 admin 200；再删 404
	if code, _ := authzDo(t, s, http.MethodDelete, "/feedback/"+id, "tok-r", ""); code != http.StatusForbidden {
		t.Fatalf("read 档删除 = %d（期望 403）", code)
	}
	foreign := &storage.FindingFeedback{
		Platform: "gitea", Owner: "other", Repo: "secret", FindingFP: "fp0other000001",
		Bot: "go-expert", Label: "false_positive",
	}
	if err := s.store.UpsertFindingFeedback(context.Background(), foreign); err != nil {
		t.Fatalf("seed 跨仓反馈失败: %v", err)
	}
	if code, _ := authzDo(t, s, http.MethodDelete, "/feedback/"+foreign.ID, "tok-a", ""); code != http.StatusForbidden {
		t.Fatalf("跨仓条目 admin 删除 = %d（期望 403）", code)
	}
	code, body = authzDo(t, s, http.MethodDelete, "/feedback/"+id, "tok-a", "")
	if code != http.StatusOK || !feedbackDecode(t, body).Data.Deleted {
		t.Fatalf("删除 = %d body=%s", code, body)
	}
	if code, _ := authzDo(t, s, http.MethodDelete, "/feedback/"+id, "tok-a", ""); code != http.StatusNotFound {
		t.Fatalf("重复删除 = %d（期望 404）", code)
	}
	code, body = authzDo(t, s, http.MethodGet, "/feedback?platform=gitea&owner=myorg&repo=app", "tok-r", "")
	if code != http.StatusOK || feedbackDecode(t, body).Data.Total != 0 {
		t.Fatalf("删除后列表应为空: code=%d body=%s", code, body)
	}
}
