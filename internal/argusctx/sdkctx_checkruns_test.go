package argusctx

import (
	"net/http"
	"strings"
	"testing"
)

func TestCombineCI(t *testing.T) {
	cases := []struct{ a, b, want string }{
		{CIStateSuccess, CIStateSuccess, CIStateSuccess},
		{CIStateSuccess, CIStatePending, CIStatePending},
		{CIStateSuccess, CIStateFailure, CIStateFailure},
		{CIStateSuccess, CIStateUnknown, CIStateUnknown}, // 未知即 fail-closed 阻断档
		{CIStateFailure, CIStateUnknown, CIStateFailure},
		{CIStatePending, CIStateUnknown, CIStatePending},
		{CIStateUnknown, CIStateUnknown, CIStateUnknown},
	}
	for _, c := range cases {
		if got := combineCI(c.a, c.b); got != c.want {
			t.Errorf("combine(%s,%s)=%s want %s", c.a, c.b, got, c.want)
		}
	}
}

func TestEvalCIStatusNoTokenIsUnknown(t *testing.T) {
	// rawTokenFor 未装配 / 空 token → unknown（fail-closed）
	s := &SDKCtx{rawTokenFor: func(string) string { return "" }}
	state, detail := s.evalGitHubCheckRuns(t.Context(), "o", "r", "sha")
	if state != CIStateUnknown {
		t.Fatalf("state=%s want unknown (%s)", state, detail)
	}
}

// TestEvalGitHubCheckRunsBoundedResponse 响应体超过 checkRunsMaxBytes 时
// 必须如实判 unknown（截断的 JSON 不得当完整报文解析）。
func TestEvalGitHubCheckRunsBoundedResponse(t *testing.T) {
	stubGitHubHTTP(t, func(*http.Request) (*http.Response, error) {
		body := `{"total_count":1,"check_runs":[{"status":"completed","conclusion":"success","name":"` +
			strings.Repeat("x", checkRunsMaxBytes) + `"}]}`
		return httpJSONResponse(http.StatusOK, body), nil
	})
	s := &SDKCtx{rawTokenFor: func(string) string { return "tok" }}
	state, detail := s.evalGitHubCheckRuns(t.Context(), "o", "r", "sha")
	if state != CIStateUnknown || !strings.Contains(detail, "too large") {
		t.Fatalf("state=%s detail=%q, want unknown/too large", state, detail)
	}
}

// TestEvalGitHubCheckRunsSuccess 正常单页响应经 httpjson.DoRaw 读到 success。
func TestEvalGitHubCheckRunsSuccess(t *testing.T) {
	stubGitHubHTTP(t, func(r *http.Request) (*http.Response, error) {
		if got := r.Header.Get("Authorization"); got != "Bearer tok" {
			t.Errorf("Authorization = %q", got)
		}
		return httpJSONResponse(http.StatusOK,
			`{"total_count":1,"check_runs":[{"status":"completed","conclusion":"success","name":"ci"}]}`), nil
	})
	s := &SDKCtx{rawTokenFor: func(string) string { return "tok" }}
	state, detail := s.evalGitHubCheckRuns(t.Context(), "o", "r", "sha")
	if state != CIStateSuccess {
		t.Fatalf("state=%s want success (%s)", state, detail)
	}
}
