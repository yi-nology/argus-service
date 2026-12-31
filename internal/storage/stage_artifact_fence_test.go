package storage

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/yi-nology/argus/internal/tenant"
)

// TestMergeTaskStageArtifactsFencedEpoch 失租旧执行体的 checkpoint 不得覆盖
// 接管方的阶段产物（WithoutCancel 后取消不再是围栏，必须显式 epoch 围栏）。
func TestMergeTaskStageArtifactsFencedEpoch(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "stage-fence.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	s.RunnerID = "runner-a"
	ctx := context.Background()
	task := NewTask("code_review", "gitea", "o", "r", "sf-1")
	if err := s.CreateTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	old, ok, err := s.ClaimNextPending(ctx)
	if err != nil || !ok {
		t.Fatalf("claim old: ok=%v err=%v", ok, err)
	}
	oldCtx := WithExecFence(tenant.NewContext(ctx, old.TenantID), ExecFence{TaskID: old.ID, Epoch: old.ExecEpoch})
	if err := s.MergeTaskStageArtifacts(oldCtx, old.ID, map[string]string{"stage_progress": "R1"}); err != nil {
		t.Fatalf("旧 epoch 正常写入: %v", err)
	}
	if _, err := s.TaskHandoff(ctx, old.ID, "", "ops"); err != nil {
		t.Fatal(err)
	}
	fresh, ok, err := s.ClaimNextPending(ctx)
	if err != nil || !ok || fresh.ID != old.ID {
		t.Fatalf("claim fresh: ok=%v err=%v", ok, err)
	}
	newCtx := WithExecFence(tenant.NewContext(ctx, fresh.TenantID), ExecFence{TaskID: fresh.ID, Epoch: fresh.ExecEpoch})
	if err := s.MergeTaskStageArtifacts(newCtx, fresh.ID, map[string]string{"stage_progress": "R4"}); err != nil {
		t.Fatalf("新 epoch 写入: %v", err)
	}
	// 旧执行体（epoch 已失租）试图回写更早阶段：必须被拒（静默丢弃）。
	if err := s.MergeTaskStageArtifacts(oldCtx, old.ID, map[string]string{"stage_progress": "R2", "r2_extra": "stale"}); err != nil {
		t.Fatalf("旧 epoch 写入应静默丢弃而非报错: %v", err)
	}
	got, err := s.GetTask(ctx, fresh.ID)
	if err != nil {
		t.Fatal(err)
	}
	arts := DecodeJSONMap(got.StageArtifacts)
	if arts["stage_progress"] != "R4" {
		t.Fatalf("旧执行体 checkpoint 覆盖了接管方进度: %+v", arts)
	}
	if _, has := arts["r2_extra"]; has {
		t.Fatalf("旧执行体产物键不应写入: %+v", arts)
	}
}
