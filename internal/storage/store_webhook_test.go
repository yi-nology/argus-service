// store_webhook_test.go —— G4 订阅/投递账本与 D4 入站留痕的存储行为单测。

package storage

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// TestWebhookSubscriptionLifecycle 订阅 CRUD 全环：建 → 列/查 → 启停 → 删。
// 停用（disabled）不是删：历史投递要可追溯，启停是流量开关而非生命周期。
func TestWebhookSubscriptionLifecycle(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()

	sub := &WebhookSubscription{Name: "ci-hook", URL: "https://example.com/hook",
		Secret: "sek", EventTypes: "task.done,task.failed", CreatedBy: "admin"}
	if err := s.CreateWebhookSubscription(ctx, sub); err != nil {
		t.Fatalf("创建订阅失败: %v", err)
	}
	if sub.ID == "" || sub.Status != WebhookSubStatusActive {
		t.Fatalf("创建后应有 ID 且状态 active，got id=%q status=%q", sub.ID, sub.Status)
	}

	got, err := s.GetWebhookSubscription(ctx, sub.ID)
	if err != nil || got == nil {
		t.Fatalf("查回失败: err=%v got=%v", err, got)
	}
	if got.URL != sub.URL || got.EventTypes != sub.EventTypes {
		t.Fatalf("查回字段漂移: %+v", got)
	}
	rows, err := s.ListWebhookSubscriptions(ctx)
	if err != nil || len(rows) != 1 {
		t.Fatalf("列订阅应 1 条，got %d err=%v", len(rows), err)
	}

	changed, err := s.SetWebhookSubscriptionStatus(ctx, sub.ID, WebhookSubStatusDisabled)
	if err != nil || !changed {
		t.Fatalf("启停失败: changed=%v err=%v", changed, err)
	}
	got, _ = s.GetWebhookSubscription(ctx, sub.ID)
	if got.Status != WebhookSubStatusDisabled {
		t.Fatalf("停用后状态应 disabled，got %q", got.Status)
	}

	if err := s.DeleteWebhookSubscription(ctx, sub.ID); err != nil {
		t.Fatalf("删除失败: %v", err)
	}
	got, err = s.GetWebhookSubscription(ctx, sub.ID)
	if err != nil || got != nil {
		t.Fatalf("删除后查无应 (nil,nil)，got %v err=%v", got, err)
	}
}

// TestWebhookDeliveryLedger 投递账本状态机：入账幂等（EventKey 唯一）→ 认领
// CAS（重复认领至多一方赢）→ delivered / 退避 / 死信 / 人工重投。
func TestWebhookDeliveryLedger(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()

	row := &WebhookOutDelivery{TenantID: "default", SubscriptionID: "ws-1",
		EventKey: "task.done:t-1|ws-1", EventType: "task.done", Payload: `{"task_id":"t-1"}`}
	if err := s.EnqueueWebhookDelivery(ctx, row); err != nil {
		t.Fatalf("入账失败: %v", err)
	}
	// now 取在入账之后：入账写 next_at=入账时刻，认领的到期判定（next_at<=now）
	// 才覆盖得到（测试时钟与写入时钟同源先后有序）。
	now := time.Now()
	// 同键再入账 = 幂等吞（同一次业务事件对同一订阅只投一次）
	dup := &WebhookOutDelivery{TenantID: "default", SubscriptionID: "ws-1",
		EventKey: "task.done:t-1|ws-1", EventType: "task.done", Payload: "again"}
	if err := s.EnqueueWebhookDelivery(ctx, dup); err != nil {
		t.Fatalf("重复入账不应报错（OnConflict DoNothing）: %v", err)
	}
	listed, err := s.ListWebhookDeliveries(ctx, "", "", 10)
	if err != nil || len(listed) != 1 {
		t.Fatalf("同键应只 1 条账目，got %d err=%v", len(listed), err)
	}

	// 认领：CAS——第二次认领（同一 attempts 旧值）必须拿不到。
	claimed, err := s.ClaimDueWebhookDeliveries(ctx, now, 10, 2*time.Minute)
	if err != nil || len(claimed) != 1 {
		t.Fatalf("首次认领应 1 条，got %d err=%v", len(claimed), err)
	}
	if claimed[0].Attempts != 1 {
		t.Fatalf("认领应计一次尝试，got %d", claimed[0].Attempts)
	}
	again, err := s.ClaimDueWebhookDeliveries(ctx, now, 10, 2*time.Minute)
	if err != nil || len(again) != 0 {
		t.Fatalf("租约期内不应二次认领，got %d err=%v", len(again), err)
	}

	// 失败未耗尽 → 退避（pending + next_at 到期点 + last_error 留痕）
	nextAt := now.Add(time.Minute)
	if err := s.RescheduleWebhookDelivery(ctx, claimed[0].ID, nextAt, "502 bad gateway"); err != nil {
		t.Fatalf("退避回写失败: %v", err)
	}
	got, _ := s.GetWebhookDelivery(ctx, claimed[0].ID)
	// 时间比较用容差：PG 存微秒、Go 带纳秒，往返截断后 .Equal() 必假
	//（SQLite 不截断，所以这类断言只有多方言测试能抓到）。
	if got.Status != StatusPending || !almostEqual(got.NextAt, nextAt) || got.LastError != "502 bad gateway" {
		t.Fatalf("退避后应 pending@nextAt 且留痕，got %+v", got)
	}
	// 未到期不认领
	if rows, _ := s.ClaimDueWebhookDeliveries(ctx, now, 10, 2*time.Minute); len(rows) != 0 {
		t.Fatalf("未到期不应认领，got %d", len(rows))
	}

	// 耗尽 → 死信（failed）
	if err := s.FailWebhookDelivery(ctx, got.ID, "6 次尝试耗尽"); err != nil {
		t.Fatalf("死信回写失败: %v", err)
	}
	// 死信人工重投：attempts 归零、回 pending、立即可发
	ok, err := s.RequeueWebhookDelivery(ctx, got.ID, now)
	if err != nil || !ok {
		t.Fatalf("人工重投失败: ok=%v err=%v", ok, err)
	}
	got, _ = s.GetWebhookDelivery(ctx, got.ID)
	if got.Status != StatusPending || got.Attempts != 0 || got.NextAt.After(now.Add(time.Second)) {
		t.Fatalf("重投后应 pending/attempts=0/立即可发，got %+v", got)
	}
	// 成功终态。认领时点推后 1s：requeue 把 next_at 置为 now，而 MySQL
	// DATETIME(3) 存毫秒、比较用完整精度——同刻比较在方言上是不稳边界
	//（本地 SQLite 过、CI MySQL 挂）。语义不变：「重投后稍候即可再发」。
	claimed2, err := s.ClaimDueWebhookDeliveries(ctx, now.Add(time.Second), 10, 2*time.Minute)
	if err != nil || len(claimed2) != 1 {
		t.Fatalf("重投后应可再认领，got %d err=%v", len(claimed2), err)
	}
	if err := s.MarkWebhookDeliveryDelivered(ctx, claimed2[0].ID); err != nil {
		t.Fatalf("delivered 回写失败: %v", err)
	}
	got, _ = s.GetWebhookDelivery(ctx, got.ID)
	if got.Status != WebhookDelivDelivered {
		t.Fatalf("终态应 delivered，got %q", got.Status)
	}
}

// TestWebhookInboundPayloadRecord 入站留痕：写入 → 查回 → 平台/时间过滤；
// 重放行的 ReplayOf 血缘可查（D4 的对照面）。
func TestWebhookInboundPayloadRecord(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	base := time.Now().Add(-time.Hour)

	orig := &WebhookInboundPayload{TenantID: "default", Platform: "github",
		EventID: "gh-1", EventType: "pull_request", Payload: `{"action":"opened"}`,
		SignatureOK: true, TaskID: "t-1", Outcome: WebhookOutcomeAccepted,
		Reason: "建任务", ReceivedAt: base}
	if err := s.InsertWebhookInboundPayload(ctx, orig); err != nil {
		t.Fatalf("留痕写入失败: %v", err)
	}
	replay := &WebhookInboundPayload{TenantID: "default", Platform: "github",
		EventID: "gh-1", EventType: "pull_request", Payload: `{"action":"opened"}`,
		SignatureOK: true, TaskID: "t-1", Outcome: WebhookOutcomeSkipped,
		Reason: "重复投递，命中既有任务", ReplayOf: orig.ID, ReceivedAt: base.Add(time.Minute)}
	if err := s.InsertWebhookInboundPayload(ctx, replay); err != nil {
		t.Fatalf("重放留痕写入失败: %v", err)
	}

	got, err := s.GetWebhookInboundPayload(ctx, replay.ID)
	if err != nil || got == nil || got.ReplayOf != orig.ID {
		t.Fatalf("重放行血缘应指向原记录，got %+v err=%v", got, err)
	}
	rows, err := s.ListWebhookInboundPayloads(ctx, "github", base.Add(-time.Minute), 10)
	if err != nil || len(rows) != 2 {
		t.Fatalf("平台+时间过滤应 2 条，got %d err=%v", len(rows), err)
	}
	rows, err = s.ListWebhookInboundPayloads(ctx, "gitlab", time.Time{}, 10)
	if err != nil || len(rows) != 0 {
		t.Fatalf("别的平台不应命中，got %d err=%v", len(rows), err)
	}
	rows, err = s.ListWebhookInboundPayloads(ctx, "", base.Add(30*time.Second), 10)
	if err != nil || len(rows) != 1 || rows[0].ID != replay.ID {
		t.Fatalf("时间下界过滤应只剩重放行，got %+v err=%v", rows, err)
	}
}

// TestWebhookModelJSONShape 三张 webhook 表的 JSON 形态是 API 契约：
// 键必须 snake_case（与全站信封一致），Secret 不得外泄。
func TestWebhookModelJSONShape(t *testing.T) {
	b, err := json.Marshal(WebhookSubscription{ID: "s1", URL: "https://x", Secret: "sekret", EventTypes: "task.done", Status: "active"})
	if err != nil {
		t.Fatal(err)
	}
	got := string(b)
	for _, want := range []string{`"id":"s1"`, `"url":"https://x"`, `"event_types":"task.done"`, `"status":"active"`} {
		if !strings.Contains(got, want) {
			t.Fatalf("缺 snake_case 键 %s：%s", want, got)
		}
	}
	if strings.Contains(got, "sekret") {
		t.Fatalf("Secret 不得序列化出去：%s", got)
	}

	b2, _ := json.Marshal(WebhookInboundPayload{ID: "w1", Platform: "github", SignatureOK: true, Outcome: "accepted"})
	got2 := string(b2)
	for _, want := range []string{`"platform":"github"`, `"signature_ok":true`, `"outcome":"accepted"`} {
		if !strings.Contains(got2, want) {
			t.Fatalf("入站行缺 snake_case 键 %s：%s", want, got2)
		}
	}
}

// almostEqual 时间近似比较（微秒容差）：跨方言存储精度不同，纳秒级 .Equal() 会假红。
func almostEqual(a, b time.Time) bool {
	d := a.Sub(b)
	if d < 0 {
		d = -d
	}
	return d < time.Millisecond
}
