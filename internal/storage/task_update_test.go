// task_update_test.go —— 任务行局部字段回写（D2/G6）行为测试。

package storage

import (
	"context"
	"testing"
)

// TestUpdateTaskTraceIDIdempotent trace 根幂等：已有值不覆盖（跨重试稳定）。
func TestUpdateTaskTraceIDIdempotent(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	task := &Task{ID: "t-trace", Kind: "code_review", Platform: "github", Owner: "acme", Repo: "app", Number: "1"}
	if err := s.db.WithContext(ctx).Create(task).Error; err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateTaskTraceID(ctx, task.ID, "tr-first"); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateTaskTraceID(ctx, task.ID, "tr-second"); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetTask(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.TraceID != "tr-first" {
		t.Fatalf("TraceID = %q，期望 tr-first（已有值不覆盖）", got.TraceID)
	}
	// 空值入参是 no-op
	if err := s.UpdateTaskTraceID(ctx, task.ID, ""); err != nil {
		t.Fatal(err)
	}
}

// TestSetTaskDryRun 只允许未终态任务切换（G6）。
func TestSetTaskDryRun(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	task := &Task{ID: "t-dry", Kind: "code_review", Platform: "github", Owner: "acme", Repo: "app", Number: "2", Status: StatusPending}
	if err := s.db.WithContext(ctx).Create(task).Error; err != nil {
		t.Fatal(err)
	}
	if err := s.SetTaskDryRun(ctx, task.ID, true); err != nil {
		t.Fatal(err)
	}
	got, _ := s.GetTask(ctx, task.ID)
	if !got.DryRun {
		t.Fatal("DryRun 应为 true")
	}
	// 终态后不可切
	if err := s.db.WithContext(ctx).Model(&Task{}).Where("id = ?", task.ID).Update("status", StatusDone).Error; err != nil {
		t.Fatal(err)
	}
	if err := s.SetTaskDryRun(ctx, task.ID, false); err == nil {
		t.Fatal("终态任务切 dry_run 应报错")
	}
}
