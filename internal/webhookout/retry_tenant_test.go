// retry_tenant_test.go —— #310 重试环跨租户可见性回归：非 default 租户的投递
// 必须能被无租户 ctx 的 ticker 认领、查订阅、状态回写（此前被回调补成 default，
// 行永久不可见、卡在 pending）。

package webhookout

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/oekit/logx"

	"github.com/yi-nology/argus/internal/storage"
	"github.com/yi-nology/argus/internal/tenant"
)

func TestRetryLoopClaimsAndDeliversNonDefaultTenant(t *testing.T) {
	store := openBusStore(t)
	base := context.Background()
	tctx := tenant.NewContext(base, "tenant-a")

	var hits int
	status := http.StatusInternalServerError
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		w.WriteHeader(status)
	}))
	defer srv.Close()

	sub := &storage.WebhookSubscription{Name: "ta", URL: srv.URL, Secret: "s",
		EventTypes: "*", Status: storage.WebhookSubStatusActive}
	if err := store.CreateWebhookSubscription(tctx, sub); err != nil {
		t.Fatal(err)
	}
	if err := store.EnqueueWebhookDelivery(tctx, &storage.WebhookOutDelivery{
		SubscriptionID: sub.ID, EventKey: "task.done:t-ta|" + sub.ID,
		EventType: "task.done", Payload: `{"task_id":"t-ta"}`}); err != nil {
		t.Fatal(err)
	}

	// 默认租户 ctx 看不到 tenant-a 的行（证明账目归属 tenant-a）。
	defRows, err := store.ListWebhookDeliveries(base, "", "", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(defRows) != 0 {
		t.Fatalf("default ctx 应看不到 tenant-a 投递，got %d", len(defRows))
	}

	// 模拟 ticker：进程级 ctx 无租户声明，走 runOnceAt 必须仍能认领 tenant-a 行。
	runOnceAt(base, store, logx.Nop(), time.Now())
	if hits != 1 {
		t.Fatalf("tenant-a 投递应被认领并发送 1 次，实际 %d", hits)
	}
	rows, err := store.ListWebhookDeliveries(tenant.WithoutScope(base), "", "", 10)
	if err != nil || len(rows) != 1 {
		t.Fatalf("应恰 1 条账目，got %d err=%v", len(rows), err)
	}
	row := rows[0]
	if row.TenantID != "tenant-a" {
		t.Fatalf("账目应归属 tenant-a，got %q", row.TenantID)
	}
	if row.Status != storage.StatusPending || row.Attempts != 1 || row.LastError == "" {
		t.Fatalf("500 后应 pending/attempts=1/last_error 留痕，got %q/%d/%q",
			row.Status, row.Attempts, row.LastError)
	}

	// 时钟前进 + 目标恢复 2xx：退避重排后投递成功落 delivered。
	if err := store.RescheduleWebhookDelivery(tenant.WithoutScope(base), row.ID,
		time.Now().Add(-time.Second), row.LastError); err != nil {
		t.Fatal(err)
	}
	status = http.StatusOK
	runOnceAt(base, store, logx.Nop(), time.Now())
	rows, err = store.ListWebhookDeliveries(tenant.WithoutScope(base), "", "", 10)
	if err != nil || len(rows) != 1 {
		t.Fatalf("应恰 1 条账目，got %d err=%v", len(rows), err)
	}
	if rows[0].Status != storage.WebhookDelivDelivered || rows[0].Attempts != 2 {
		t.Fatalf("恢复后应 delivered/attempts=2，got %q/%d", rows[0].Status, rows[0].Attempts)
	}
}
