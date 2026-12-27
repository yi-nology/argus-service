// service_task_events_test.go —— V14-d 持久化执行事件补读（#348）服务面契约：
// 游标语义（after/nextAfter）、过旧游标 truncated 哨兵（不静默丢）、
// 任务读面可见性与租户约束（跨仓/跨租户 404 不泄露存在性）、参数 400。
package service

import (
	"context"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yi-nology/argus/internal/storage"
	"github.com/yi-nology/argus/internal/tenant"
)

func eventsTestSvc(t *testing.T) (*Service, *storage.Store, *storage.Task) {
	t.Helper()
	st, err := storage.Open(filepath.Join(t.TempDir(), "task-events.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	task := storage.NewTask("code_review", "gitea", "myorg", "app", "1")
	task.Status = storage.StatusDone
	if err := st.CreateTask(context.Background(), task); err != nil {
		t.Fatal(err)
	}
	return &Service{Store: st, Log: testLogger{}}, st, task
}

func TestListTaskEventsCursorAndSentinel(t *testing.T) {
	s, st, task := eventsTestSvc(t)
	ctx := context.Background()
	now := time.Now()
	for i, typ := range []string{"started", "output", "finished"} {
		if _, err := st.AppendExecEvent(ctx, task.ID, typ, []byte("p"+typ), now.Add(time.Duration(i)*time.Millisecond)); err != nil {
			t.Fatalf("append %s: %v", typ, err)
		}
	}
	resp, status := s.ListTaskEvents(adminCtx(), task.ID, 0)
	if status != http.StatusOK {
		t.Fatalf("从头补读 = %d", status)
	}
	if len(resp.Events) != 3 || resp.Events[0].Seq != 1 || resp.Events[2].Seq != 3 {
		t.Fatalf("事件序列失真: %+v", resp.Events)
	}
	if resp.Events[0].Type != "started" || resp.Events[2].Type != "finished" {
		t.Fatalf("事件类型失真: %+v", resp.Events)
	}
	if resp.Truncated == nil || *resp.Truncated || resp.NextAfter == nil || *resp.NextAfter != 3 {
		t.Fatalf("截断/游标字段失真: truncated=%v next=%v", resp.Truncated, resp.NextAfter)
	}
	if resp.Events[1].Payload == nil || *resp.Events[1].Payload != "poutput" {
		t.Fatalf("payload 未透出: %+v", resp.Events[1])
	}
	// 断连后从 after=2 续读：只拿到 3。
	resp, status = s.ListTaskEvents(adminCtx(), task.ID, 2)
	if status != http.StatusOK || len(resp.Events) != 1 || resp.Events[0].Seq != 3 {
		t.Fatalf("游标续读失真: status=%d events=%+v", status, resp.Events)
	}
	// 追平：空集，nextAfter 保持原游标。
	resp, status = s.ListTaskEvents(adminCtx(), task.ID, 3)
	if status != http.StatusOK || len(resp.Events) != 0 || *resp.NextAfter != 3 || *resp.Truncated {
		t.Fatalf("追平响应失真: %+v", resp)
	}
	// 参数/不存在。
	if _, status := s.ListTaskEvents(adminCtx(), "", 0); status != http.StatusBadRequest {
		t.Fatalf("空 task_id = %d, want 400", status)
	}
	if _, status := s.ListTaskEvents(adminCtx(), task.ID, -1); status != http.StatusBadRequest {
		t.Fatalf("负 after = %d, want 400", status)
	}
	if _, status := s.ListTaskEvents(adminCtx(), "no-such-task", 0); status != http.StatusNotFound {
		t.Fatalf("不存在任务 = %d, want 404", status)
	}

	// 过旧游标：追加到超过保留口径 4096 → 最旧 seq1 被裁，after=0 首条为 truncated 哨兵。
	truncTask := storage.NewTask("code_review", "gitea", "myorg", "app", "2")
	truncTask.Status = storage.StatusDone
	if err := st.CreateTask(ctx, truncTask); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < storage.DefaultExecEventsRetention+1; i++ {
		if _, err := st.AppendExecEvent(ctx, truncTask.ID, "output", nil, now); err != nil {
			t.Fatalf("append #%d: %v", i+1, err)
		}
	}
	resp, status = s.ListTaskEvents(adminCtx(), truncTask.ID, 0)
	if status != http.StatusOK {
		t.Fatalf("截断任务补读 = %d", status)
	}
	if resp.Truncated == nil || !*resp.Truncated {
		t.Fatalf("过旧游标应标记 truncated: %+v", resp.Truncated)
	}
	if len(resp.Events) != storage.DefaultExecEventsRetention+1 {
		t.Fatalf("哨兵+保留事件数 = %d, want %d", len(resp.Events), storage.DefaultExecEventsRetention+1)
	}
	sentinel := resp.Events[0]
	if sentinel.Type != "truncated" || sentinel.Seq != 1 ||
		sentinel.Payload == nil || !strings.Contains(*sentinel.Payload, `"dropped":1`) {
		t.Fatalf("truncated 哨兵失真: %+v", sentinel)
	}
	if resp.NextAfter == nil || *resp.NextAfter != int64(storage.DefaultExecEventsRetention+1) {
		t.Fatalf("nextAfter = %v", resp.NextAfter)
	}
	// 游标进入保留区间（after=1）后不再发哨兵。
	resp, _ = s.ListTaskEvents(adminCtx(), truncTask.ID, 1)
	if *resp.Truncated || len(resp.Events) != storage.DefaultExecEventsRetention || resp.Events[0].Seq != 2 {
		t.Fatalf("保留区间内不应有哨兵: truncated=%v n=%d first=%d", *resp.Truncated, len(resp.Events), resp.Events[0].Seq)
	}
}

func TestListTaskEventsVisibilityAndTenant(t *testing.T) {
	s, st, task := eventsTestSvc(t)
	if _, err := st.AppendExecEvent(context.Background(), task.ID, "started", nil, time.Now()); err != nil {
		t.Fatal(err)
	}
	// 跨仓 token：按不存在处理（404 不泄露存在性，同任务读面）。
	other := ContextWithTokenRepos(ContextWithScope(context.Background(), "read"), "gitea:other/*")
	if _, status := s.ListTaskEvents(other, task.ID, 0); status != http.StatusNotFound {
		t.Fatalf("跨仓补读 = %d, want 404", status)
	}
	// 约束内 token：正常。
	mine := ContextWithTokenRepos(ContextWithScope(context.Background(), "read"), "gitea:myorg/*")
	if resp, status := s.ListTaskEvents(mine, task.ID, 0); status != http.StatusOK || len(resp.Events) != 1 {
		t.Fatalf("约束内补读失真: status=%d resp=%+v", status, resp)
	}
	// 租户隔离：非 default 租户任务对 default 读者不可见；本租户可读。
	txCtx := tenant.NewContext(context.Background(), "tenant-events")
	taskX := storage.NewTask("code_review", "gitea", "myorg", "app", "9")
	taskX.TenantID = "tenant-events"
	taskX.Status = storage.StatusDone
	if err := st.CreateTask(txCtx, taskX); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AppendExecEvent(txCtx, taskX.ID, "started", nil, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, status := s.ListTaskEvents(adminCtx(), taskX.ID, 0); status != http.StatusNotFound {
		t.Fatalf("跨租户补读 = %d, want 404", status)
	}
	readerX := tenant.NewContext(ContextWithScope(context.Background(), "read"), "tenant-events")
	if resp, status := s.ListTaskEvents(readerX, taskX.ID, 0); status != http.StatusOK || len(resp.Events) != 1 {
		t.Fatalf("本租户补读失真: status=%d resp=%+v", status, resp)
	}
}
