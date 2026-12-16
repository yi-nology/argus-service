// service_taskrun_test.go —— #14 统一观测读面：身份/冻结计划/用量聚合/可见性。
package service

import (
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/yi-nology/argus/internal/domain"
	"github.com/yi-nology/argus/internal/plugin"
	"github.com/yi-nology/argus/internal/storage"
)

func taskRunTestService(t *testing.T) *Service {
	t.Helper()
	st, err := storage.Open(filepath.Join(t.TempDir(), "taskrun.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return &Service{Store: st, Log: testLogger{}}
}

func TestGetTaskRunAggregates(t *testing.T) {
	s := taskRunTestService(t)
	ctx := adminCtx()
	task := storage.NewTask(domain.TaskKindCodeReview, "gitea", "acme", "app", "1")
	task.HeadSHA = "sha-1"
	task.TraceID = "tr-123"
	if err := s.Store.CreateTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	plan := map[string]any{
		"execution": "native",
		"bots":      []map[string]any{{"slug": "go-expert", "version": 1}},
	}
	planRaw, _ := json.Marshal(plan)
	usageRaw := `{"reported":true,"input_tokens":10,"output_tokens":5}`
	if err := s.Store.MergeTaskArtifacts(ctx, task.ID, map[string]string{
		plugin.ArtifactReviewPlanSnapshot: string(planRaw),
		plugin.ArtifactAttemptID:          "att-9",
		plugin.ArtifactDelegatedMode:      "code_review",
		plugin.ArtifactHarnessUsage:       usageRaw,
		plugin.ArtifactWorkflowSlug:       "wf-x",
	}); err != nil {
		t.Fatal(err)
	}
	// 两个 attempt 的用量事件（n1 两条、n2 一条）
	mk := func(inv, attempt string, in, out int) *storage.UsageEvent {
		return &storage.UsageEvent{
			TaskID: task.ID, InvocationID: inv, AttemptID: attempt,
			Platform: "gitea", Owner: "acme", Repo: "app",
			InputTokens: in, OutputTokens: out, Status: "settled",
		}
	}
	for _, ev := range []*storage.UsageEvent{
		mk(task.ID+"|n1|a", "n1", 10, 5),
		mk(task.ID+"|n1|b", "n1", 20, 10),
		mk(task.ID+"|n2|a", "n2", 30, 15),
	} {
		if err := s.Store.RecordUsageEvent(ctx, ev); err != nil {
			t.Fatal(err)
		}
	}

	data, ok := s.GetTaskRun(ctx, task.ID)
	if !ok {
		t.Fatal("可见任务应返回数据")
	}
	if data["attempt_id"] != "n2" || data["trace_id"] != "tr-123" {
		t.Fatalf("身份失真：%+v", data)
	}
	att := data["attempts"].([]string)
	if len(att) != 2 || att[0] != "n1" || att[1] != "n2" {
		t.Fatalf("attempts 失真：%v", att)
	}
	u := data["usage"].(map[string]any)
	if u["calls"].(int) != 3 || u["input"].(int) != 60 || u["output"].(int) != 30 {
		t.Fatalf("用量聚合失真：%+v", u)
	}
	ps := data["plan_snapshot"].(map[string]any)
	if ps["execution"] != "native" {
		t.Fatalf("冻结计划失真：%+v", ps)
	}
	if data["harness_usage"].(map[string]any)["reported"] != true {
		t.Fatalf("harness_usage 失真：%+v", data["harness_usage"])
	}
	if data["delegated_mode"] != "code_review" || data["workflow_slug"] != "wf-x" {
		t.Fatalf("画像/编排摘要失真：%+v", data)
	}

	// 域外/不存在任务：按不存在处理（不泄露存在性）
	if _, ok := s.GetTaskRun(ctx, "ghost"); ok {
		t.Fatal("不存在任务应 ok=false")
	}
}

func TestGetTaskRunWorkflowAndTimeline(t *testing.T) {
	s := taskRunTestService(t)
	ctx := adminCtx()
	task := storage.NewTask(domain.TaskKindCodeReview, "gitea", "acme", "wf", "2")
	wf := plugin.WorkflowRunSummary{
		Slug: "wf-deep", Version: 2,
		Steps: []plugin.WorkflowStepSummary{
			{ID: "base", Bot: "go", Version: 1, Mode: "review", Status: "completed",
				Findings: 2, DurationMS: 1500, StartedAtMS: 1000, EndedAtMS: 2500,
				TokensUsed: 120, CostUSD: 0.01},
			{ID: "extra", Bot: "sec", Version: 1, Mode: "cross_review", Status: "skipped", Note: "needs 未命中"},
		},
	}
	raw, _ := json.Marshal(map[string]any{"workflow": wf})
	task.ResultJSON = string(raw)
	if err := s.Store.CreateTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	base := time.Date(2026, 12, 17, 1, 2, 3, 0, time.UTC)
	mk := func(inv, attempt string, at time.Time, input, output, cached int, cost float64) *storage.UsageEvent {
		return &storage.UsageEvent{
			TaskID: task.ID, InvocationID: inv, AttemptID: attempt,
			Platform: "gitea", Owner: "acme", Repo: "wf",
			Provider: "minimax", Model: "MiniMax-M3",
			InputTokens: input, OutputTokens: output, CachedTokens: cached, EstimatedCost: cost,
			Status: "settled", OccurredAt: at,
		}
	}
	for _, ev := range []*storage.UsageEvent{
		mk(task.ID+"|n1|a", "n1", base, 10, 5, 0, 0.001),
		mk(task.ID+"|n1|b", "n1", base.Add(2*time.Second), 20, 10, 5, 0.002),
		mk(task.ID+"|n2|a", "n2", base.Add(5*time.Second), 30, 15, 0, 0.003),
	} {
		if err := s.Store.RecordUsageEvent(ctx, ev); err != nil {
			t.Fatal(err)
		}
	}
	data, ok := s.GetTaskRun(ctx, task.ID)
	if !ok {
		t.Fatal("任务应可见")
	}
	gotWF, ok := data["workflow"].(*plugin.WorkflowRunSummary)
	if !ok || gotWF.Slug != "wf-deep" || len(gotWF.Steps) != 2 {
		t.Fatalf("workflow 未透出：%#v", data["workflow"])
	}
	if gotWF.Steps[0].StartedAtMS != 1000 || gotWF.Steps[0].EndedAtMS != 2500 {
		t.Fatalf("步骤起止时间丢失：%+v", gotWF.Steps[0])
	}
	spans, ok := data["attempt_spans"].([]map[string]any)
	if !ok || len(spans) != 2 {
		t.Fatalf("attempt_spans 数量错误：%#v", data["attempt_spans"])
	}
	if spans[0]["attempt_id"] != "n1" || spans[0]["calls"].(int) != 2 ||
		spans[0]["started_at_ms"].(int64) != base.UnixMilli() ||
		spans[0]["ended_at_ms"].(int64) != base.Add(2*time.Second).UnixMilli() {
		t.Fatalf("attempt span 聚合错误：%#v", spans[0])
	}
	calls, ok := data["call_events"].([]map[string]any)
	if !ok || len(calls) != 3 {
		t.Fatalf("call_events 错误：%#v", data["call_events"])
	}
	if calls[0]["model"] != "MiniMax-M3" || calls[0]["at_ms"].(int64) != base.UnixMilli() {
		t.Fatalf("调用事件字段错误：%#v", calls[0])
	}
	if _, has := data["created_at"]; !has {
		t.Fatalf("缺少 created_at：%#v", data)
	}
}

func TestTaskRunTimelineCapsCallEvents(t *testing.T) {
	events := make([]storage.UsageEvent, 205)
	for i := range events {
		events[i] = storage.UsageEvent{
			AttemptID: "a", OccurredAt: time.Unix(int64(1000+i), 0),
			InputTokens: 1, OutputTokens: 1, EstimatedCost: 0.001,
		}
	}
	spans, calls, total := taskRunTimeline(events)
	if total != 205 || len(calls) != 200 || len(spans) != 1 {
		t.Fatalf("截断口径错误: total=%d calls=%d spans=%d", total, len(calls), len(spans))
	}
	if want := time.Unix(1005, 0).UnixMilli(); calls[0]["at_ms"].(int64) != want {
		t.Fatalf("应保留末 200 条（首条 at_ms=%d want=%d）", calls[0]["at_ms"], want)
	}
}

func TestGetTaskRunEmptyTask(t *testing.T) {
	s := taskRunTestService(t)
	ctx := adminCtx()
	task := storage.NewTask(domain.TaskKindCodeReview, "gitea", "acme", "bare", "1")
	if err := s.Store.CreateTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	data, ok := s.GetTaskRun(ctx, task.ID)
	if !ok {
		t.Fatal("有任务应可见")
	}
	if _, has := data["attempt_id"]; has {
		t.Fatalf("无用量/无 artifact 时不应伪造 attempt：%+v", data)
	}
	if u := data["usage"].(map[string]any); u["calls"].(int) != 0 {
		t.Fatalf("零用量应 calls=0：%+v", u)
	}
}
