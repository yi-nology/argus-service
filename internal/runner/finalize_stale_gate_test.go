// finalize_stale_gate_test.go —— #309 stale 轮不得发布平台 check 与 sink 上报。
package runner

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	oagentprogress "github.com/oagentkit/runtime/progress"
	"github.com/oekit/logx"

	"github.com/yi-nology/argus/internal/config"
	"github.com/yi-nology/argus/internal/domain"
	"github.com/yi-nology/argus/internal/platformcheck"
	"github.com/yi-nology/argus/internal/plugin"
	"github.com/yi-nology/argus/internal/poster"
	"github.com/yi-nology/argus/internal/progress"
	"github.com/yi-nology/argus/internal/reportview"
	"github.com/yi-nology/argus/internal/sink"
	"github.com/yi-nology/argus/internal/storage"
	"github.com/yi-nology/argus/internal/worker"
)

// countingCheckPoster 记录 check run 创建次数（stale 门控观测面）。
type countingCheckPoster struct{ calls atomic.Int32 }

func (c *countingCheckPoster) CreateCheckRun(ctx context.Context, owner, repo string, run platformcheck.CheckRun) (int64, error) {
	c.calls.Add(1)
	return 1, nil
}

func finalizeGateFixture(t *testing.T, number string) (*Runner, *storage.Task, *countingCheckPoster, *atomic.Int32) {
	t.Helper()
	store, err := storage.Open(filepath.Join(t.TempDir(), "stale-gate-"+number+".db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	store.RunnerID = "runner-a"

	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"ok": "true"})
	}))
	t.Cleanup(srv.Close)
	ck := &countingCheckPoster{}
	r := &Runner{
		Store: store, Bus: oagentprogress.NewBus[progress.Event](), Log: logx.Nop(),
		Cfg:    &config.Config{PublicURL: "https://argus.example"},
		Checks: &platformcheck.Poster{Checks: ck, Log: logx.Nop()},
		Sink:   sink.NewReporter(srv.URL, "", logx.Nop()),
	}
	task := storage.NewTask(domain.TaskKindCodeReview, "github", "o", "r", number)
	task.HeadSHA = "head-" + number
	if err := store.CreateTask(context.Background(), task); err != nil {
		t.Fatal(err)
	}
	q := &worker.StoreQueue{Store: store}
	if _, ok, err := q.ClaimNextPending(context.Background()); err != nil || !ok {
		t.Fatalf("claim: ok=%v err=%v", ok, err)
	}
	return r, task, ck, &hits
}

func runFinalizeForGate(t *testing.T, r *Runner, task *storage.Task, stale bool) {
	t.Helper()
	pr := &plugin.PRContext{Platform: "github", Owner: "o", Repo: "r", Number: task.Number, HeadSHA: task.HeadSHA}
	out := &plugin.WorkflowOutput{
		Verdict: "request_changes", Rule: "R5.1",
		Merged:     &plugin.MergedFindings{Findings: []domain.Finding{{File: "a.go", Line: 1, Severity: "high", Comment: "bad"}}},
		PluginsRun: []string{"builtin"},
	}
	rep := reportview.Report{TaskID: task.ID, HeadSHA: task.HeadSHA, VerdictText: "⛔ 请求变更"}
	if err := finalizeAndAnnounce(r, context.Background(), task, pr, out,
		&poster.Result{Stale: stale}, rep, &plugin.DiffContext{}, time.Now()); err != nil {
		t.Fatalf("finalizeAndAnnounce: %v", err)
	}
}

// #309：stale 轮不发布 check/commit status、不上报 sink，平台检查面板不被过期结论抢占。
func TestFinalizeStaleSkipsCheckAndSink(t *testing.T) {
	r, task, ck, hits := finalizeGateFixture(t, "71")
	runFinalizeForGate(t, r, task, true)
	time.Sleep(250 * time.Millisecond)
	if got := ck.calls.Load(); got != 0 {
		t.Fatalf("stale 轮不得发布平台 check，实发 %d", got)
	}
	if got := hits.Load(); got != 0 {
		t.Fatalf("stale 轮不得上报 sink，实发 %d", got)
	}
}

// 正对照：非 stale 轮照常发布 check 与 sink（证明门控不是把假件打坏）。
func TestFinalizeDonePostsCheckAndSink(t *testing.T) {
	r, task, ck, hits := finalizeGateFixture(t, "72")
	runFinalizeForGate(t, r, task, false)
	if got := ck.calls.Load(); got != 1 {
		t.Fatalf("非 stale 轮应发布 1 次 check，实发 %d", got)
	}
	deadline := time.Now().Add(3 * time.Second)
	for hits.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if got := hits.Load(); got != 1 {
		t.Fatalf("非 stale 轮应上报 1 次 sink，实发 %d", got)
	}
}
