// bus_test.go —— G4 发布口行为：订阅匹配、事件入账、去重键幂等、无订阅零副作用。

package webhookout

import (
	"context"

	"github.com/oekit/logx"
	"testing"

	"github.com/yi-nology/argus/internal/domain"
	"github.com/yi-nology/argus/internal/storage"
)

// TestBusPublishMatchesSubscriptions 订阅匹配 + 入账 + 通配符。
func TestBusPublishMatchesSubscriptions(t *testing.T) {
	store := openBusStore(t)
	b := NewBus(store, nil)
	ctx := context.Background()

	// 精确订阅 task.done
	if err := store.CreateWebhookSubscription(ctx, &storage.WebhookSubscription{
		ID: "s1", URL: "https://example.invalid/a", EventTypes: "task.done", Status: "active",
	}); err != nil {
		t.Fatal(err)
	}
	// 通配订阅
	if err := store.CreateWebhookSubscription(ctx, &storage.WebhookSubscription{
		ID: "s2", URL: "https://example.invalid/b", EventTypes: "*", Status: "active",
	}); err != nil {
		t.Fatal(err)
	}
	// 事件不匹配的订阅
	if err := store.CreateWebhookSubscription(ctx, &storage.WebhookSubscription{
		ID: "s3", URL: "https://example.invalid/c", EventTypes: "merge.done", Status: "active",
	}); err != nil {
		t.Fatal(err)
	}

	if err := b.PublishEvent(ctx, "task.done", "task:t1", map[string]any{"id": "t1"}); err != nil {
		t.Fatal(err)
	}

	delivs, err := store.ListWebhookDeliveries(ctx, "", "", 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(delivs) != 2 {
		t.Fatalf("应给 s1/s2 各入账一条，got %d", len(delivs))
	}
	subs := map[string]bool{}
	for _, d := range delivs {
		subs[d.SubscriptionID] = true
		if d.Status != "pending" {
			t.Fatalf("新投递应 pending，got %q", d.Status)
		}
	}
	if !subs["s1"] || !subs["s2"] {
		t.Fatalf("入账订阅 = %v，期望含 s1/s2", subs)
	}
}

// TestBusPublishDedupByEventKey 同一事件键重复发布 = 幂等（不重复入账）。
func TestBusPublishDedupByEventKey(t *testing.T) {
	store := openBusStore(t)
	b := NewBus(store, nil)
	ctx := context.Background()
	if err := store.CreateWebhookSubscription(ctx, &storage.WebhookSubscription{
		ID: "s1", URL: "https://example.invalid/a", EventTypes: "*", Status: "active",
	}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		if err := b.PublishEvent(ctx, "task.done", "task:t-dup", map[string]any{"id": "t"}); err != nil {
			t.Fatal(err)
		}
	}
	delivs, _ := store.ListWebhookDeliveries(ctx, "", "", 50)
	if len(delivs) != 1 {
		t.Fatalf("同一事件键应只入账一次，got %d", len(delivs))
	}
}

// TestBusNoSubscriptionNoDelivery 无订阅 = 零副作用（不入账、不报错）。
func TestBusNoSubscriptionNoDelivery(t *testing.T) {
	store := openBusStore(t)
	b := NewBus(store, nil)
	ctx := context.Background()
	if err := b.PublishEvent(ctx, "task.done", "task:t-x", map[string]any{"id": "t"}); err != nil {
		t.Fatal(err)
	}
	delivs, _ := store.ListWebhookDeliveries(ctx, "", "", 50)
	if len(delivs) != 0 {
		t.Fatalf("无订阅不该入账，got %d", len(delivs))
	}
}

// TestMatchEventTypes 事件匹配词表（精确 / 通配 / 逗号列表）。
func TestMatchEventTypes(t *testing.T) {
	cases := []struct {
		spec string
		ev   string
		want bool
	}{
		{"*", "task.done", true},
		{"task.done", "task.done", true},
		{"task.done", "task.failed", false},
		{"task.done,task.failed", "task.failed", true},
		{"", "task.done", false},
	}
	for _, c := range cases {
		if got := matchEventTypes(c.spec, c.ev); got != c.want {
			t.Fatalf("matchEventTypes(%q,%q) = %v，期望 %v", c.spec, c.ev, got, c.want)
		}
	}
}

// TestNotifyUsesDefaultBus Notify* 走默认发布口：装配后可投、未装配静默旁路。
func TestNotifyUsesDefaultBus(t *testing.T) {
	store := openBusStore(t)
	b := NewBus(store, testBusLogger())
	SetDefault(b)
	defer SetDefault(nil)
	ctx := context.Background()

	if err := store.CreateWebhookSubscription(ctx, &storage.WebhookSubscription{
		ID: "s1", URL: "https://example.invalid/a", EventTypes: "*", Status: "active",
	}); err != nil {
		t.Fatal(err)
	}

	task := &storage.Task{ID: "t-1", Kind: "code_review", Platform: "github",
		Owner: "acme", Repo: "app", Number: "9", HeadSHA: "abc", Status: "done", Verdict: "approve"}
	NotifyTaskDone(ctx, task)
	NotifyTaskFailed(ctx, task)
	NotifyFindingCreated(ctx, task, domain.Finding{File: "a.go", Line: 3, Severity: "high", Comment: "x"})
	NotifyApprovalPending(ctx, task, 2)
	NotifyEvent(ctx, "merge.done", "op:1", map[string]any{"ok": true})

	delivs, err := store.ListWebhookDeliveries(ctx, "", "", 50)
	if err != nil {
		t.Fatal(err)
	}
	// task.done / task.failed / finding.created / approval.pending / merge.done = 5 条
	if len(delivs) != 5 {
		t.Fatalf("应入账 5 条，got %d: %+v", len(delivs), delivs)
	}
}

// TestNotifyWithoutDefaultBus 未装配 = 静默旁路（不 panic、不入账）。
func TestNotifyWithoutDefaultBus(t *testing.T) {
	SetDefault(nil)
	defer SetDefault(nil)
	ctx := context.Background()
	task := &storage.Task{ID: "t-x"}
	NotifyTaskDone(ctx, task) // 不该炸
	NotifyEvent(ctx, "merge.done", "op:x", nil)
}

// TestRunOnceSweep 手动触发一轮投递：pending 且到期的行被处理。
func TestRunOnceSweep(t *testing.T) {
	store := openBusStore(t)
	b := NewBus(store, testBusLogger())
	SetDefault(b)
	defer SetDefault(nil)
	ctx := context.Background()

	if err := store.CreateWebhookSubscription(ctx, &storage.WebhookSubscription{
		ID: "s1", URL: "https://example.invalid/a", EventTypes: "*", Status: "active",
	}); err != nil {
		t.Fatal(err)
	}
	NotifyTaskDone(ctx, &storage.Task{ID: "t-sweep", Platform: "github", Owner: "a", Repo: "b", Number: "1"})

	// 跑一轮（目标域名不可达 → 失败重排，但行状态会推进）
	RunOnce(ctx, store, testBusLogger())

	delivs, err := store.ListWebhookDeliveries(ctx, "", "", 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(delivs) != 1 {
		t.Fatalf("应有 1 条投递记录，got %d", len(delivs))
	}
	if delivs[0].Attempts == 0 {
		t.Fatal("RunOnce 应推进尝试次数")
	}
}

// testBusLogger 测试用真 logger（nil 会在 GoSafe 里被吞）。
func testBusLogger() logx.Logger { return logx.NewSlogLogger("webhookout-test") }
