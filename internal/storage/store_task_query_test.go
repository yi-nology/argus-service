// store_task_query_test.go —— 热路径任务查询的列裁剪行为回归（只选必需列）。

package storage

import (
	"context"
	"testing"
	"time"
)

func TestGetLastReviewedDiffSelectsResultJSONOnly(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	task := NewTask("code_review", "gitea", "acme", "app", "7")
	task.HeadSHA = "sha-1"
	if err := s.CreateTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	if err := s.FinishTask(ctx, task.ID, StatusDone, "comment", "very long report", `{"verdict":"comment","diff_text":"=== a.go（修改） ===\n+foo\n"}`, "", 0, 42); err != nil {
		t.Fatal(err)
	}
	diff, err := s.GetLastReviewedDiff(ctx, "gitea", "acme", "app", "7")
	if err != nil || diff == "" || diff != "=== a.go（修改） ===\n+foo\n" {
		t.Fatalf("GetLastReviewedDiff = (%q, %v)", diff, err)
	}
}

func TestLastDoneTaskFinishedAtSelectsFinishedAtOnly(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	older := time.Now().Add(-2 * time.Hour)
	newer := time.Now().Add(-5 * time.Minute)
	t1 := NewTask("code_review", "gitea", "acme", "app", "8")
	t1.HeadSHA = "sha-1"
	if err := s.CreateTask(ctx, t1); err != nil {
		t.Fatal(err)
	}
	if err := s.FinishTask(ctx, t1.ID, StatusDone, "comment", "r1", "{}", "", 0, 1); err != nil {
		t.Fatal(err)
	}
	if err := s.db.WithContext(ctx).Model(&Task{}).Where("id = ?", t1.ID).Update("finished_at", older).Error; err != nil {
		t.Fatal(err)
	}
	t2 := NewTask("code_review", "gitea", "acme", "app", "8")
	t2.HeadSHA = "sha-2"
	if err := s.CreateTask(ctx, t2); err != nil {
		t.Fatal(err)
	}
	if err := s.FinishTask(ctx, t2.ID, StatusDone, "comment", "r2", "{}", "", 0, 2); err != nil {
		t.Fatal(err)
	}
	if err := s.db.WithContext(ctx).Model(&Task{}).Where("id = ?", t2.ID).Update("finished_at", newer).Error; err != nil {
		t.Fatal(err)
	}
	got, ok, err := s.LastDoneTaskFinishedAt(ctx, "gitea", "acme", "app", "8")
	if err != nil || !ok || got.Sub(newer) > time.Second || got.Sub(newer) < -time.Second {
		t.Fatalf("LastDoneTaskFinishedAt = (%v, %v, %v), want ~%v", got, ok, err, newer)
	}
}
