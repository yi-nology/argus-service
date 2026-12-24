// service_webhook_tenant_inbound_test.go —— #296 回归：入站 webhook 留痕必须
// 在解析出事件仓库并反查 tenant_repos 之后落库（归映射租户）；跨租户回填
// outcome 必须失败而不是静默 0 行。
package service

import (
	"context"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/yi-nology/argus/internal/storage"
	"github.com/yi-nology/argus/internal/tenant"
)

func TestWebhookInboundRecordedUnderMappedTenant(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "wh-tenant-inbound.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	const secret = "whsec-tenant-inbound"
	svc := replayService(t, st, secret)

	ctxA := tenant.NewContext(context.Background(), "tenant-a")
	if err := st.UpsertTenantRepo(ctxA, storageTenantRepo("gitea", "owner", "repo", "tenant-a")); err != nil {
		t.Fatal(err)
	}

	resp, code := svc.processWebhook(context.Background(), signedGiteaInbound(t, secret, "delivery-tenant-1", giteaPROpenedFixture), "gitea")
	if code != http.StatusOK || resp == nil || resp.Status != whAccepted {
		t.Fatalf("webhook 应建任务成功: code=%d resp=%+v", code, resp)
	}

	rowsA, err := st.ListWebhookInboundPayloads(ctxA, "gitea", time.Time{}, 50)
	if err != nil {
		t.Fatal(err)
	}
	var hit *storage.WebhookInboundPayload
	for i := range rowsA {
		if rowsA[i].EventID == "delivery-tenant-1" {
			hit = &rowsA[i]
			break
		}
	}
	if hit == nil {
		t.Fatalf("tenant-a 应可见本租户入站留痕: %+v", rowsA)
	}
	if hit.TaskID == "" || hit.Outcome != "task_created" {
		t.Fatalf("入站留痕应带 task_id 与 task_created: %+v", hit)
	}

	rowsDefault, err := st.ListWebhookInboundPayloads(context.Background(), "gitea", time.Time{}, 50)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rowsDefault {
		if r.EventID == "delivery-tenant-1" {
			t.Fatalf("映射租户的入站留痕不应落入 default: %+v", r)
		}
	}

	task, err := st.GetTask(ctxA, hit.TaskID)
	if err != nil || task.TenantID != "tenant-a" {
		t.Fatalf("派生任务应归属 tenant-a: task=%+v err=%v", task, err)
	}

	// 跨租户回填 outcome 必须报错（不能静默 0 行吞掉）。
	if err := st.UpdateWebhookInboundPayloadOutcome(context.Background(), hit.ID, "", "tampered"); err == nil {
		t.Fatal("跨租户回填 outcome 应返回错误")
	}
	got, err := st.GetWebhookInboundPayload(ctxA, hit.ID)
	if err != nil || got == nil || got.Outcome != "task_created" {
		t.Fatalf("跨租户回填不得改动该行: got=%+v err=%v", got, err)
	}
	if err := st.UpdateWebhookInboundPayloadOutcome(ctxA, hit.ID, hit.TaskID, "accepted"); err != nil {
		t.Fatalf("同租户回填应成功: %v", err)
	}
	got, err = st.GetWebhookInboundPayload(ctxA, hit.ID)
	if err != nil || got == nil || got.Outcome != "accepted" {
		t.Fatalf("同租户回填未生效: got=%+v err=%v", got, err)
	}
}
