// usage_cost_http_test.go —— 成本与配额视图路由契约（#354）：信封/鉴权/
// 仓库行过滤/非法月份 400。
package e2e

import (
	"net/http"
	"strings"
	"testing"
)

func TestUsageCostHTTPContract(t *testing.T) {
	s := newStack(t, stackOpts{apiTokens: "tok-r:read@gitea:myorg/*"})
	seedDoneTask(t, s, "gitea", "myorg", "app", "cccccccccccccccccccc")
	seedDoneTask(t, s, "gitea", "other", "secret", "dddddddddddddddddddd")

	code, body := authzDo(t, s, http.MethodGet, "/usage/cost", "tok-r", "")
	if code != http.StatusOK {
		t.Fatalf("GET /usage/cost = %d body=%s", code, body)
	}
	for _, want := range []string{`"quota_total":100`, `"repos"`, `"bots"`, `"workflow_steps"`,
		`"myorg"`, `"app"`} {
		if !strings.Contains(body, want) {
			t.Fatalf("响应缺 %s: %s", want, body)
		}
	}
	if strings.Contains(body, "secret") || strings.Contains(body, `"other"`) {
		t.Fatalf("约束外仓库行透出: %s", body)
	}

	code, body = authzDo(t, s, http.MethodGet, "/usage/cost?month=2026-13", "tok-r", "")
	if code != http.StatusBadRequest || !strings.Contains(body, "YYYY-MM") {
		t.Fatalf("非法月份应 400 + 可读原因: code=%d body=%s", code, body)
	}

	code, _ = authzDo(t, s, http.MethodGet, "/usage/cost", "", "")
	if code != http.StatusUnauthorized {
		t.Fatalf("匿名访问应 401，got %d", code)
	}
}
