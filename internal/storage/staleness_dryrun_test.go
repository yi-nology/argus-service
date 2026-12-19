package storage

import (
	"context"
	"testing"
	"time"
)

// TestStalenessIgnoresDryRunTasks dry-run 评测任务不回帖，不能作为"更晚接管"把
// 正式审查任务压成 stale（否则提交 dry-run 评测会把真实审查结果静默丢掉）。
func TestStalenessIgnoresDryRunTasks(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	base := mkTask("t-base", nil, "sha-a")
	if err := s.CreateTask(ctx, base); err != nil {
		t.Fatal(err)
	}
	time.Sleep(10 * time.Millisecond)
	dry := mkTask("t-dry", nil, "sha-b")
	dry.DryRun = true
	if err := s.CreateTask(ctx, dry); err != nil {
		t.Fatal(err)
	}
	stale, err := s.HasNewerNonFailedTask(ctx, "gitea", "acme", "app", "7", "t-base", base.CreatedAt)
	if err != nil || stale {
		t.Fatalf("dry-run 更晚任务不应构成 staleness: stale=%v err=%v", stale, err)
	}
	time.Sleep(10 * time.Millisecond)
	real := mkTask("t-real", nil, "sha-c")
	if err := s.CreateTask(ctx, real); err != nil {
		t.Fatal(err)
	}
	stale, err = s.HasNewerNonFailedTask(ctx, "gitea", "acme", "app", "7", "t-base", base.CreatedAt)
	if err != nil || !stale {
		t.Fatalf("正式更晚任务应构成 staleness: stale=%v err=%v", stale, err)
	}
}
