package pollertask

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/yi-nology/go-git-platform/model"
	"github.com/yi-nology/go-git-platform/provider"

	"github.com/oekit/logx"

	oagentprogress "github.com/oagentkit/runtime/progress"
	"github.com/yi-nology/argus/internal/argusctx"
	"github.com/yi-nology/argus/internal/progress"
	"github.com/yi-nology/argus/internal/storage"
	"github.com/yi-nology/argus/internal/tenant"
)

// ---------- pollOnce 行为套件（v3.112.0）：此前 pollOnce 零直接锚点，
// 而 poller 是 215 试点常开的生产任务源（golden 只覆盖 webhook 源）。 ----------

// listFakePR 打桩平台：按页返回预设 CR 集，记录收到的查询参数。
type listFakePR struct {
	provider.Provider

	pages [][]*model.ChangeRequest
	got   []provider.ListCROptions
}

func (f *listFakePR) ListCRs(_ context.Context, opts provider.ListCROptions) ([]*model.ChangeRequest, *int, error) {
	f.got = append(f.got, opts)
	total := len(f.pages)
	if opts.Page < 1 || opts.Page > len(f.pages) {
		return nil, &total, nil
	}
	return f.pages[opts.Page-1], &total, nil
}

func cr(num, sha string, state model.CRState, draft bool) *model.ChangeRequest {
	return &model.ChangeRequest{Number: num, HeadSHA: sha, State: state, Draft: draft}
}

func newTestStore(t *testing.T) *storage.Store {
	t.Helper()
	store, err := storage.Open(filepath.Join(t.TempDir(), "poller.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func newPoller(t *testing.T, plat *listFakePR, store *storage.Store, bus *oagentprogress.Bus[progress.Event], skipDraft bool) *Runner {
	t.Helper()
	return &Runner{
		SDK:       argusctx.NewSDKCtxStubbed(nil, map[string]provider.Provider{"gitea": plat}),
		Store:     store,
		Targets:   []Target{{Platform: "gitea", Owner: "o", Repo: "r"}},
		SkipDraft: skipDraft,
		Log:       logx.Nop(),
		Bus:       bus,
	}
}

func pendingTasks(t *testing.T, store *storage.Store) []storage.Task {
	t.Helper()
	tasks, err := store.ListTasks(context.Background(), storage.StatusPending, 200)
	if err != nil {
		t.Fatal(err)
	}
	return tasks
}

// TestPollOnce_DiscoverAndDedup 发现 → 落库 pending + 落 outbox；同 SHA 二扫幂等跳过。
func TestPollOnce_DiscoverAndDedup(t *testing.T) {
	plat := &listFakePR{pages: [][]*model.ChangeRequest{
		{cr("7", "sha-7", model.CRStateOpened, false)},
	}}
	store := newTestStore(t)
	bus := oagentprogress.NewBus[progress.Event]()
	p := newPoller(t, plat, store, bus, false)
	ctx := context.Background()

	p.pollOnce(ctx)
	tasks := pendingTasks(t, store)
	if len(tasks) != 1 {
		t.Fatalf("应建 1 个任务, got %d", len(tasks))
	}
	tk := tasks[0]
	if tk.Kind != "requirement_compliance" || tk.Status != storage.StatusPending ||
		tk.HeadSHA != "sha-7" || tk.Number != "7" || tk.EventType != "" {
		t.Errorf("任务字段失真: %+v", tk)
	}
	// R5：task.created 只落 outbox（实例 fanout 单序发布），不再本地直发。
	rows, err := store.ListOutboxEvents(tenant.WithoutScope(ctx), 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Event.Type != progress.EventTaskCreated || rows[0].Event.TaskID != tk.ID {
		t.Fatalf("应落一条 task.created 且指向新任务: %+v", rows)
	}

	// 二扫：同 SHA 在飞 → 幂等，不叠加任务、不重复落事件。
	p.pollOnce(ctx)
	if tasks = pendingTasks(t, store); len(tasks) != 1 {
		t.Fatalf("同 SHA 二扫不应叠加任务, got %d", len(tasks))
	}
	if rows, err = store.ListOutboxEvents(tenant.WithoutScope(ctx), 0, 10); err != nil {
		t.Fatal(err)
	} else if len(rows) != 1 {
		t.Errorf("幂等跳过不应追加事件: %+v", rows)
	}
}

// TestPollOnce_Filters state 过滤防线/draft 跳过/空 SHA 跳过三道闸。
func TestPollOnce_Filters(t *testing.T) {
	plat := &listFakePR{pages: [][]*model.ChangeRequest{
		{
			cr("1", "sha-1", model.CRStateMerged, false), // 非 open：state 过滤失灵防线
			cr("2", "sha-2", model.CRStateOpened, true),  // draft
			cr("3", "", model.CRStateOpened, false),      // 空 SHA
			cr("4", "sha-4", model.CRStateOpened, false), // 唯一应建任务
		},
	}}
	store := newTestStore(t)
	p := newPoller(t, plat, store, oagentprogress.NewBus[progress.Event](), true)
	p.pollOnce(context.Background())

	tasks := pendingTasks(t, store)
	if len(tasks) != 1 || tasks[0].Number != "4" {
		t.Fatalf("过滤后应只剩 4 号任务: %+v", tasks)
	}
}

// TestPollOnce_PagingTruncated 三页打满：截断告警路径不炸，任务照建。
func TestPollOnce_PagingTruncated(t *testing.T) {
	full := func(tag string) []*model.ChangeRequest {
		out := make([]*model.ChangeRequest, 0, 30)
		for i := range 30 {
			out = append(out, cr(fmt.Sprintf("%s-%d", tag, i), fmt.Sprintf("sha-%s-%d", tag, i),
				model.CRStateOpened, false))
		}
		return out
	}
	plat := &listFakePR{pages: [][]*model.ChangeRequest{full("a"), full("b"), full("c")}}
	store := newTestStore(t)
	p := newPoller(t, plat, store, oagentprogress.NewBus[progress.Event](), false)
	p.MaxPages = 3
	p.pollOnce(context.Background())

	if tasks := pendingTasks(t, store); len(tasks) != 90 {
		t.Fatalf("三页 90 个 PR 应全部建任务, got %d", len(tasks))
	}
	if len(plat.got) != 3 {
		t.Errorf("应恰好翻 3 页, got %d", len(plat.got))
	}
}

// TestPollOnce_ListFailed 平台查询失败（未配置的 Provider）：不建任务不 panic。
func TestPollOnce_ListFailed(t *testing.T) {
	store := newTestStore(t)
	p := newPoller(t, &listFakePR{}, store, oagentprogress.NewBus[progress.Event](), false)
	p.Targets = []Target{{Platform: "nope", Owner: "o", Repo: "r"}}
	p.pollOnce(context.Background())
	if tasks := pendingTasks(t, store); len(tasks) != 0 {
		t.Errorf("列表失败不应建任务: %+v", tasks)
	}
}

// TestParseTargets 解析器：合法/非法混合、大小写归一。
func TestParseTargets(t *testing.T) {
	targets, errs := ParseTargets("Gitea:o/r, bad-item, , gitlab:grp/sub/proj, x:y")
	if len(targets) != 2 {
		t.Fatalf("应解析出 2 个合法目标: %+v", targets)
	}
	if targets[0].Platform != "gitea" || targets[0].Owner != "o" || targets[0].Repo != "r" {
		t.Errorf("大小写归一失真: %+v", targets[0])
	}
	if len(errs) != 2 {
		t.Fatalf("应记 2 个非法项: %v", errs)
	}
}

// TestParseTargetsRejectsEmptyPlatform 空 platform（":owner/repo"）此前被当作
// 合法目标并在 effectiveTargets 静默丢弃——必须报错而不是让人以为在轮询。
func TestParseTargetsRejectsEmptyPlatform(t *testing.T) {
	targets, errs := ParseTargets(":o/r, gitea:o/r")
	if len(targets) != 1 || targets[0].Platform != "gitea" {
		t.Fatalf("应只接受带 platform 的目标: %+v", targets)
	}
	if len(errs) != 1 {
		t.Fatalf("空 platform 应记入 errs: %v", errs)
	}
}

// TestPollOnce_TenantGateAndAttribution v9.7.0：租户平台准入在 API 调用前
// 短路；放行时任务归属 tenant_repos 映射租户（此前恒 default）。
func TestPollOnce_TenantGateAndAttribution(t *testing.T) {
	plat := &listFakePR{pages: [][]*model.ChangeRequest{
		{cr("9", "sha-9", model.CRStateOpened, false)},
	}}
	store := newTestStore(t)
	ctx := context.Background()
	if err := store.UpsertTenantRepo(ctx, storage.TenantRepo{
		TenantID: "t1", Platform: "gitea", Owner: "o", Repo: "r",
	}); err != nil {
		t.Fatal(err)
	}
	p := newPoller(t, plat, store, nil, false)

	seenTenant := ""
	p.Allowed = func(ctx context.Context, platform string) bool {
		seenTenant = tenant.FromContext(ctx)
		return false
	}
	p.pollOnce(ctx)
	if len(plat.got) != 0 {
		t.Fatalf("准入拒绝仍调用了 ListCRs：%d", len(plat.got))
	}
	if seenTenant != "t1" {
		t.Fatalf("准入判定租户 = %q，want t1", seenTenant)
	}
	if tasks := pendingTasks(t, store); len(tasks) != 0 {
		t.Fatalf("准入拒绝仍建任务：%d", len(tasks))
	}

	p.Allowed = func(ctx context.Context, platform string) bool { return true }
	p.pollOnce(ctx)
	tasks, err := store.ListTasks(tenant.NewContext(ctx, "t1"), storage.StatusPending, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(tasks) != 1 {
		t.Fatalf("放行后应建 1 个 t1 任务，got %d", len(tasks))
	}
}
