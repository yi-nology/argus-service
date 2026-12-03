// retry_test.go —— G4 重试退避与死信的行为单测：退避档位、失败重排、耗尽进
// 死信、成功落 delivered、死信人工重投。

package webhookout

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/oekit/logx"

	"github.com/yi-nology/argus/internal/outbound"
	"github.com/yi-nology/argus/internal/storage"
)

func openBusStore(t *testing.T) *storage.Store {
	t.Helper()
	// 单测投递目标是本机 httptest 127.0.0.1 与假域名 example.invalid；
	// 生产默认已切 ModeEnforce，测试中显式置 ModeOff 并在 Cleanup 恢复。
	outbound.Configure(outbound.ModeOff, nil, nil)
	t.Cleanup(func() { outbound.Configure(outbound.ModeEnforce, nil, nil) })
	s, err := storage.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

// TestBackoffAfterSchedule 退避表契约：1m/5m/30m/2h/6h，越界封顶末档。
func TestBackoffAfterSchedule(t *testing.T) {
	want := []time.Duration{
		time.Minute, 5 * time.Minute, 30 * time.Minute, 2 * time.Hour, 6 * time.Hour,
	}
	for i, w := range want {
		if got := backoffAfter(i + 1); got != w {
			t.Fatalf("第 %d 次失败的退避应 %v，got %v", i+1, w, got)
		}
	}
	if got := backoffAfter(99); got != want[len(want)-1] {
		t.Fatalf("越界应封顶末档 %v，got %v", want[len(want)-1], got)
	}
	if got := backoffAfter(0); got != want[0] {
		t.Fatalf("0 次失败按 1 档兜底，got %v", got)
	}
}

// TestRetryExhaustsToDeadLetter 全链路死信：目标恒 500 → 每次失败按档退避 →
// 第 maxDeliveryAttempts 次失败转 failed（死信）→ 人工重投回 pending。
func TestRetryExhaustsToDeadLetter(t *testing.T) {
	store := openBusStore(t)
	ctx := context.Background()

	var hits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	sub := &storage.WebhookSubscription{Name: "bad", URL: srv.URL, Secret: "s",
		EventTypes: "*", Status: storage.WebhookSubStatusActive}
	if err := store.CreateWebhookSubscription(ctx, sub); err != nil {
		t.Fatal(err)
	}
	if err := store.EnqueueWebhookDelivery(ctx, &storage.WebhookOutDelivery{
		SubscriptionID: sub.ID, EventKey: "task.done:t-1|" + sub.ID,
		EventType: "task.done", Payload: `{"task_id":"t-1"}`}); err != nil {
		t.Fatal(err)
	}

	// 逐轮驱动：认领（attempts+1）→ 发送失败 → 退避；用 Reschedule 把 next_at
	// 推回过去模拟时钟前进，省真实等待。
	for attempt := 1; attempt <= maxDeliveryAttempts; attempt++ {
		runOnceAt(ctx, store, logx.Nop(), time.Now())
		row := mustRow(t, store)
		if row.Attempts != attempt {
			t.Fatalf("第 %d 轮后 attempts=%d", attempt, row.Attempts)
		}
		switch {
		case attempt < maxDeliveryAttempts:
			if row.Status != storage.StatusPending {
				t.Fatalf("第 %d 次失败后应 pending（退避重试），got %q", attempt, row.Status)
			}
			delay := time.Until(row.NextAt)
			if delay < backoffAfter(attempt)-30*time.Second || delay > backoffAfter(attempt)+30*time.Second {
				t.Fatalf("第 %d 次失败的 next_at 应≈ now+%v，实际距今 %v", attempt, backoffAfter(attempt), delay)
			}
			// 时钟前进：把退避到期点推回过去
			if err := store.RescheduleWebhookDelivery(ctx, row.ID, time.Now().Add(-time.Second), row.LastError); err != nil {
				t.Fatal(err)
			}
		default:
			if row.Status != storage.StatusFailed {
				t.Fatalf("尝试耗尽应 failed（死信），got %q", row.Status)
			}
			if row.LastError == "" {
				t.Fatal("死信应留 last_error（人工处置先看这条）")
			}
		}
	}
	if hits != maxDeliveryAttempts {
		t.Fatalf("应恰好发 %d 次（1 首投+4 重试），实际 %d", maxDeliveryAttempts, hits)
	}

	// 死信人工重投：回 pending、attempts 归零；随后目标恢复 2xx → delivered。
	ok, err := store.RequeueWebhookDelivery(ctx, mustRow(t, store).ID, time.Now())
	if err != nil || !ok {
		t.Fatalf("人工重投失败: ok=%v err=%v", ok, err)
	}
	srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(HeaderSignature) == "" || r.Header.Get(HeaderDelivery) == "" {
			t.Errorf("投递头缺失: %v", r.Header)
		}
		w.WriteHeader(http.StatusNoContent)
	})
	runOnceAt(ctx, store, logx.Nop(), time.Now())
	if row := mustRow(t, store); row.Status != storage.WebhookDelivDelivered {
		t.Fatalf("目标恢复后应 delivered，got %q err=%q", row.Status, row.LastError)
	}
}

// TestRetryDeliversOnFirstTry 成功侧：2xx 一次即 delivered，不再重试。
func TestRetryDeliversOnFirstTry(t *testing.T) {
	store := openBusStore(t)
	ctx := context.Background()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	sub := &storage.WebhookSubscription{Name: "ok", URL: srv.URL, Secret: "s",
		EventTypes: "*", Status: storage.WebhookSubStatusActive}
	if err := store.CreateWebhookSubscription(ctx, sub); err != nil {
		t.Fatal(err)
	}
	if err := store.EnqueueWebhookDelivery(ctx, &storage.WebhookOutDelivery{
		SubscriptionID: sub.ID, EventKey: "task.done:t-2|" + sub.ID,
		EventType: "task.done", Payload: `{"task_id":"t-2"}`}); err != nil {
		t.Fatal(err)
	}
	runOnceAt(ctx, store, logx.Nop(), time.Now())
	row := mustRow(t, store)
	if row.Status != storage.WebhookDelivDelivered || row.Attempts != 1 {
		t.Fatalf("首投成功应 delivered/attempts=1，got %q/%d", row.Status, row.Attempts)
	}
}

// TestRetryDeadLettersWhenSubscriptionGone 订阅已删的在途投递：死信留账，
// 不静默丢（投递账本是审计事实）。
func TestRetryDeadLettersWhenSubscriptionGone(t *testing.T) {
	store := openBusStore(t)
	ctx := context.Background()
	sub := &storage.WebhookSubscription{Name: "gone", URL: "https://example.com/h", Secret: "s",
		EventTypes: "*", Status: storage.WebhookSubStatusActive}
	if err := store.CreateWebhookSubscription(ctx, sub); err != nil {
		t.Fatal(err)
	}
	if err := store.EnqueueWebhookDelivery(ctx, &storage.WebhookOutDelivery{
		SubscriptionID: sub.ID, EventKey: "task.done:t-3|" + sub.ID,
		EventType: "task.done", Payload: "{}"}); err != nil {
		t.Fatal(err)
	}
	if err := store.DeleteWebhookSubscription(ctx, sub.ID); err != nil {
		t.Fatal(err)
	}
	runOnceAt(ctx, store, logx.Nop(), time.Now())
	row := mustRow(t, store)
	if row.Status != storage.StatusFailed {
		t.Fatalf("订阅已删应死信，got %q", row.Status)
	}
}

func mustRow(t *testing.T, store *storage.Store) *storage.WebhookOutDelivery {
	t.Helper()
	rows, err := store.ListWebhookDeliveries(context.Background(), "", "", 10)
	if err != nil || len(rows) != 1 {
		t.Fatalf("应恰 1 条账目，got %d err=%v", len(rows), err)
	}
	return &rows[0]
}
