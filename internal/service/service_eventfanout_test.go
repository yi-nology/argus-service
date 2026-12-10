// service_eventfanout_test.go —— 跨副本事件 fanout 回归（P1-05，#10 / R5）：
// 状态事件只落 outbox，实例 fanout 单序发布；agent.delta 本地即时、跨实例
// 回灌按 instance_id 跳过本实例行（不再需要 EventSeen 去重环）。
package service

import (
	"context"
	"testing"
	"time"

	oagentprogress "github.com/oagentkit/runtime/progress"

	"github.com/yi-nology/argus/internal/plugin"
	"github.com/yi-nology/argus/internal/progress"
	"github.com/yi-nology/argus/internal/storage"
	"github.com/yi-nology/argus/internal/tenant"
)

// TestOutboxFanoutCrossInstance 双 Service（各自 Bus、同一 outbox 表）模拟双副本：
// A 发布状态事件 → A/B 的 fanout 各自按行 ID 单序送达本地 Bus，且各仅一份。
func TestOutboxFanoutCrossInstance(t *testing.T) {
	dsn := "file://" + t.TempDir() + "/fanout.db"
	storeA, err := storage.Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = storeA.Close() })
	// 同库第二实例（fanout 读同一 outbox 表）
	storeB, err := storage.Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = storeB.Close() })

	busA, busB := oagentprogress.NewBus[progress.Event](), oagentprogress.NewBus[progress.Event]()
	svcA := &Service{Bus: busA, Store: storeA, Cfg: nil, Log: testLogger{}}
	svcB := &Service{Bus: busB, Store: storeB, Cfg: nil, Log: testLogger{}}

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	svcA.StartOutboxFanout(ctx)
	svcB.StartOutboxFanout(ctx)

	chB, cancelB := busB.Subscribe(ctx)
	defer cancelB()
	chA, cancelA := busA.Subscribe(ctx)
	defer cancelA()

	// A 发布：只落 outbox（fanout 单序发布，SignalWake 唤醒本实例环）
	svcA.publishProgress(progress.Event{
		Type: progress.EventTaskCreated, TaskID: "t-x", Platform: "gitea",
		Owner: "o", Repo: "r", Number: "9",
	})

	// A 订阅者经本实例 fanout 收到（SignalWake 路径；行 ID 已装配为游标）
	select {
	case ev := <-chA:
		if ev.TaskID != "t-x" {
			t.Fatalf("A 本地事件载荷失真: %+v", ev)
		}
		if ev.OutboxID == 0 {
			t.Fatalf("状态事件必须携带 OutboxID（SSE 游标）: %+v", ev)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("本实例 fanout 未送达（SignalWake/单序发布失效）")
	}

	// B 订阅者经 fanout 收到（跨实例，≤500ms 轮询 + 余量）
	select {
	case ev := <-chB:
		if ev.TaskID != "t-x" || ev.Type != progress.EventTaskCreated {
			t.Fatalf("跨实例事件载荷失真: %+v", ev)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("跨实例事件 3s 未送达（fanout 失效）")
	}

	// 单序单发：继续等 1s，两个实例都不应再收到同一行
	time.Sleep(1200 * time.Millisecond)
	for name, ch := range map[string]<-chan progress.Event{"A": chA, "B": chB} {
		select {
		case ev := <-ch:
			t.Fatalf("%s 收到重复投递: %+v", name, ev)
		default:
		}
	}
}

// TestOutboxFanoutSameInstanceNoDup R5 回归：状态事件不再本地直发——同实例
// 订阅者只经 fanout 收到一份（EventSeen 去重环已删除）。
func TestOutboxFanoutSameInstanceNoDup(t *testing.T) {
	dsn := "file://" + t.TempDir() + "/sameinst.db"
	store, err := storage.Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	bus := oagentprogress.NewBus[progress.Event]()
	svc := &Service{Bus: bus, Store: store, Cfg: nil, Log: testLogger{}}

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	svc.StartOutboxFanout(ctx)

	ch, cancelSub := bus.Subscribe(ctx)
	defer cancelSub()

	svc.publishProgress(progress.Event{
		Type: progress.EventTaskCreated, TaskID: "t-dup", Platform: "gitea",
		Owner: "o", Repo: "r", Number: "1",
	})

	select {
	case ev := <-ch:
		if ev.TaskID != "t-dup" {
			t.Fatalf("本地事件载荷失真: %+v", ev)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("本实例 fanout 未送达")
	}

	// 等 ≥1 轮询周期：单序发布只写一次，不得回灌重复
	time.Sleep(1200 * time.Millisecond)
	select {
	case ev := <-ch:
		t.Fatalf("同实例事件重复投递: %+v", ev)
	default:
	}
}

// TestOutboxFanoutDeltaSkipsOwnInstance delta 快路径：本实例本地即时且 fanout
// 按 instance_id 跳过自己的行；跨实例照常回灌一份。
func TestOutboxFanoutDeltaSkipsOwnInstance(t *testing.T) {
	dsn := "file://" + t.TempDir() + "/delta.db"
	storeA, err := storage.Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = storeA.Close() })
	storeB, err := storage.Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = storeB.Close() })

	busA, busB := oagentprogress.NewBus[progress.Event](), oagentprogress.NewBus[progress.Event]()
	svcA := &Service{Bus: busA, Store: storeA, Cfg: nil, Log: testLogger{}}
	svcB := &Service{Bus: busB, Store: storeB, Cfg: nil, Log: testLogger{}}

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	svcA.StartOutboxFanout(ctx)
	svcB.StartOutboxFanout(ctx)

	chA, cancelA := busA.Subscribe(ctx)
	defer cancelA()
	chB, cancelB := busB.Subscribe(ctx)
	defer cancelB()

	svcA.publishQADeltaTenant(context.Background(), "gitea", "o", "r", "1",
		plugin.AgentDelta{Phase: "text", Text: "你", Iteration: 1})

	// A：本地快路径即时送达（不等 fanout）
	select {
	case ev := <-chA:
		if ev.Type != progress.EventAgentDelta || ev.Delta != "你" {
			t.Fatalf("本地 delta 载荷失真: %+v", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("本地 delta 快路径未送达")
	}

	// B：跨实例 fanout 送达
	select {
	case ev := <-chB:
		if ev.Type != progress.EventAgentDelta || ev.Delta != "你" {
			t.Fatalf("跨实例 delta 载荷失真: %+v", ev)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("跨实例 delta 未送达")
	}

	// A 等 ≥1 轮询周期：自己的 delta 行必须被 instance_id 跳过，不重复
	time.Sleep(1200 * time.Millisecond)
	select {
	case ev := <-chA:
		t.Fatalf("本实例 delta 重复投递（instance_id 跳行失效）: %+v", ev)
	default:
	}
}

// TestAuthorizeEventFilter SSE 事件过滤（P0-02 配套回归：P1-05 事件源不影响可见性）。
func TestAuthorizeEventFilter(t *testing.T) {
	svc := &Service{Cfg: configForRepomap("/tmp", "")}
	ctx := ContextWithTokenRepos(context.Background(), "gitea:myorg/*")
	cases := []struct {
		platform, owner, repo string
		want                  bool
	}{
		{"gitea", "myorg", "app", true},
		{"gitea", "other", "secret", false},
		{"", "", "", true},              // 无仓语义事件放行
		{"local", "", "", true},         // 本地任务与 taskVisible 口径一致
		{"gitlab", "myorg", "b", false}, // pattern 含平台维度：跨平台同仓库组不匹配
	}
	for _, c := range cases {
		if got := svc.AuthorizeEvent(ctx, c.platform, c.owner, c.repo, tenant.Default); got != c.want {
			t.Fatalf("AuthorizeEvent(%s/%s/%s)=%v 期望 %v", c.platform, c.owner, c.repo, got, c.want)
		}
	}
	// 2026-12-05 审计：default 事件不得对非 default 租户放行（严格同租户）。
	ctxA := tenant.NewContext(context.Background(), "tenant-a")
	if svc.AuthorizeEvent(ctxA, "gitea", "myorg", "app", tenant.Default) {
		t.Fatal("非 default 租户不得看见 default 租户事件")
	}
	if !svc.AuthorizeEvent(ctxA, "gitea", "myorg", "app", "tenant-a") {
		t.Fatal("同租户事件应放行")
	}
}
