package webhookout

import (
	"context"
	"testing"

	"github.com/yi-nology/argus/internal/storage"
)

// TestNotifyApprovalPendingDedupKey 实测缺陷回归钉：去重键须带 head——
// 此前键只到任务 ID，同任务第二轮（新 head）的待裁决提醒被幂等账本当重投
// 吞掉；注释「一任务一轮一次」与行为不符。钉：不同 head 入账两条。
func TestNotifyApprovalPendingDedupKey(t *testing.T) {
	store := openBusStore(t)
	b := NewBus(store, testBusLogger())
	SetDefault(b)
	t.Cleanup(func() { SetDefault(nil) })
	ctx := context.Background()
	if err := store.CreateWebhookSubscription(ctx, &storage.WebhookSubscription{
		ID: "s1", URL: "https://example.invalid/a", EventTypes: "*", Status: "active",
	}); err != nil {
		t.Fatal(err)
	}

	NotifyApprovalPending(ctx, &storage.Task{ID: "t-1", HeadSHA: "head-a"}, 2)
	NotifyApprovalPending(ctx, &storage.Task{ID: "t-1", HeadSHA: "head-b"}, 1)

	delivs, err := store.ListWebhookDeliveries(ctx, "", "", 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(delivs) != 2 {
		t.Fatalf("不同 head 应入账 2 条（键含 head 才不被幂等吞）: %d", len(delivs))
	}
}
