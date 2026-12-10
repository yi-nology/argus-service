package pollertask

import (
	"context"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/oekit/logx"
	"github.com/yi-nology/go-git-platform/model"
	"github.com/yi-nology/go-git-platform/provider"

	oagentprogress "github.com/oagentkit/runtime/progress"
	"github.com/yi-nology/argus/internal/argusctx"
	"github.com/yi-nology/argus/internal/progress"
	"github.com/yi-nology/argus/internal/storage"
	"github.com/yi-nology/argus/internal/tenant"
)

type counting404Provider struct {
	provider.Provider
	calls atomic.Int32
}

func (c *counting404Provider) ListCRs(context.Context, provider.ListCROptions) ([]*model.ChangeRequest, *int, error) {
	c.calls.Add(1)
	return nil, nil, fmt.Errorf("GET /repos: 404 %w", provider.ErrNotFound)
}

// TestPollerThreeStrikeActuallySkipsDuringCooldown 验证连续 3 次 404 后冷却期内
// 真正跳过 ListCRs HTTP 调用（不再每轮狂发 404），冷却满 1h 后自动探活一次。
func TestPollerThreeStrikeActuallySkipsDuringCooldown(t *testing.T) {
	store := newTestStore(t)
	plat := &counting404Provider{}
	now := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	p := &Runner{
		SDK:     argusctx.NewSDKCtxStubbed(nil, map[string]provider.Provider{"gitea": plat}),
		Store:   store,
		Targets: []Target{{Platform: "gitea", Owner: "o", Repo: "gone"}},
		Log:     logx.Nop(),
		Now:     func() time.Time { return now },
	}
	ctx := context.Background()
	for range 5 {
		p.pollOnce(ctx)
	}
	if got := plat.calls.Load(); got != 3 {
		t.Fatalf("3 振后冷却期内应跳过 ListCRs，实际调用次数=%d want 3", got)
	}
	// 推进 61 分钟过冷却窗，应自动探活 1 次
	now = now.Add(61 * time.Minute)
	p.pollOnce(ctx)
	if got := plat.calls.Load(); got != 4 {
		t.Fatalf("冷却到期应探测 1 次，实际调用次数=%d want 4", got)
	}
}

// TestPollerMergesDynamicTargetsAndTenantEvent 验证静态+动态仓库去重合并、
// MaxPages 可配、以及 task.created 落 outbox 时携带正确租户归属（R5：事件由
// 实例 fanout 单序发布，poll 侧只落 outbox）。
func TestPollerMergesDynamicTargetsAndTenantEvent(t *testing.T) {
	store := newTestStore(t)
	ctx := context.Background()
	if err := store.UpsertTenantRepo(ctx, storage.TenantRepo{
		TenantID: "tenant-x", Platform: "gitea", Owner: "org", Repo: "dyn",
	}); err != nil {
		t.Fatal(err)
	}

	plat := &listFakePR{
		pages: [][]*model.ChangeRequest{{cr("7", "sha7", model.CRStateOpened, false)}},
	}

	p := &Runner{
		SDK:      argusctx.NewSDKCtxStubbed(nil, map[string]provider.Provider{"gitea": plat}),
		Store:    store,
		Targets:  []Target{{Platform: "gitea", Owner: "org", Repo: "static"}},
		MaxPages: 4,
		Log:      logx.Nop(),
		Bus:      oagentprogress.NewBus[progress.Event](),
		DynamicTargets: func(context.Context) []Target {
			return []Target{
				{Platform: "gitea", Owner: "org", Repo: "static"}, // 与静态重复，应去重
				{Platform: "gitea", Owner: "org", Repo: "dyn"},
			}
		},
	}
	p.pollOnce(ctx)

	if len(plat.got) != 2 {
		t.Fatalf("静态+动态去重后应恰好查 2 个仓，got %d (%+v)", len(plat.got), plat.got)
	}
	rows, err := store.ListOutboxEvents(tenant.WithoutScope(ctx), 0, 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("应落 2 条 task.created，got %d (%+v)", len(rows), rows)
	}
	var seenTenantX bool
	for _, r := range rows {
		if r.Event.Repo == "dyn" && r.Event.Tenant == "tenant-x" {
			seenTenantX = true
		}
	}
	if !seenTenantX {
		t.Fatal("poller.publishCreated 落 outbox 落库未携带租户 tenant-x")
	}
}

// TestPublishCreatedGuards publishCreated 守卫与降级面（R5 棘轮回补）：
// nil 任务直返不解引用；outbox 落库失败 → 观测计数 + 本地 Bus 降级发布，
// 实时面不因观测面存储失败而中断（与 service.publishCreated 同契约）。
func TestPublishCreatedGuards(t *testing.T) {
	store := newTestStore(t)
	bus := oagentprogress.NewBus[progress.Event]()
	p := &Runner{Store: store, Bus: bus, Log: logx.Nop()}

	// nil 任务直返：存活即证明守卫生效
	p.publishCreated(nil)

	ch, cancel := bus.Subscribe(context.Background())
	defer cancel()

	// 关库强制 AppendOutboxEvent 失败 → 降级路径
	_ = store.Close()
	p.publishCreated(&storage.Task{
		ID: "t-degrade", TenantID: "tn", Platform: "gitea", Owner: "o", Repo: "r", Number: "7",
	})

	select {
	case ev := <-ch:
		if ev.TaskID != "t-degrade" {
			t.Fatalf("降级发布应携带任务号，got %+v", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("outbox 落库失败应降级本地 Bus 发布")
	}
}
