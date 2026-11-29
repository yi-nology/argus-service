// service_audit_query_test.go —— G11 控制面审计查询面（GET /audit）行为套件：
// 落行 → 按动作/时间过滤回看 → 非 admin 403。
package service

import (
	"context"
	"net/http"
	"testing"
	"time"

	argus "github.com/yi-nology/argus/biz/model/argus"
)

func TestListAudits(t *testing.T) {
	svc, _ := newControlPlaneSvc(t)
	// 经收口 wrapper 落两行（持久化旁路）。
	svc.audit(adminCtx(), "task.cancel", "task_id", "t-1")
	svc.audit(adminCtx(), "auth.login", "username", "alice")

	// 全量（倒序：后写的在前）。
	resp, code := svc.ListAudits(adminCtx(), &argus.ListAuditsRequest{})
	if code != http.StatusOK || resp == nil {
		t.Fatalf("全量查询: code=%d", code)
	}
	if len(resp.Entries) < 2 {
		t.Fatalf("应至少 2 行，got %d", len(resp.Entries))
	}
	if resp.Entries[0].Action != "auth.login" || resp.Entries[1].Action != "task.cancel" {
		t.Fatalf("倒序不符: %s / %s", resp.Entries[0].Action, resp.Entries[1].Action)
	}
	if resp.Entries[0].Tenant != "default" {
		t.Fatalf("租户归属应 default，got %q", resp.Entries[0].Tenant)
	}

	// 按动作过滤。
	resp, code = svc.ListAudits(adminCtx(), &argus.ListAuditsRequest{Action: strptr("task.cancel")})
	if code != http.StatusOK || len(resp.Entries) != 1 || resp.Entries[0].Action != "task.cancel" {
		t.Fatalf("动作过滤: code=%d n=%d", code, len(resp.Entries))
	}

	// 时间下界：未来时间 → 空。
	future := time.Now().Add(time.Hour).Unix()
	resp, code = svc.ListAudits(adminCtx(), &argus.ListAuditsRequest{Since: &future})
	if code != http.StatusOK || len(resp.Entries) != 0 {
		t.Fatalf("未来下界应空: code=%d n=%d", code, len(resp.Entries))
	}

	// 非 admin → 403。
	if _, code := svc.ListAudits(context.Background(), &argus.ListAuditsRequest{}); code != http.StatusForbidden {
		t.Fatalf("非 admin 应 403，got %d", code)
	}
}
