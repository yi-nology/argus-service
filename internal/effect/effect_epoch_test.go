// effect_epoch_test.go —— V14-c epoch × Intent（#347）效果层契约：
// 僵尸执行体在施加前的持有资格检查（Confirm/Renew）发现 epoch 已易主 →
// ErrLeaseLost 拒绝且 apply 未执行、不降级直通；接管方新 epoch 正常施加并可重放。
package effect

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"

	"github.com/oekit/logx"

	"github.com/yi-nology/argus/internal/storage"
)

func claimedEffectCtx(t *testing.T, st *storage.Store, runner, number string) (*storage.Task, context.Context) {
	t.Helper()
	ctx := context.Background()
	st.RunnerID = runner
	task := storage.NewTask("code_review", "gitea", "myorg", "app", number)
	task.Status = storage.StatusPending
	if err := st.CreateTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	claimed, ok, err := st.ClaimNextPending(ctx)
	if err != nil || !ok {
		t.Fatalf("ClaimNextPending ok=%v err=%v", ok, err)
	}
	return claimed, storage.WithExecFence(ctx, storage.ExecFence{TaskID: claimed.ID, Epoch: claimed.ExecEpoch})
}

// Prepare 期间被主动接管：僵尸在 Confirm（Renew）被拒 → 不施加、不降级；
// 接管方新 epoch 正常施加，且 Key 未卡死（Abandon 清理路径已撤销旧意图）。
func TestEpochSupersededZombieRejectedBeforeApply(t *testing.T) {
	st := openStore(t)
	claimed, fctx := claimedEffectCtx(t, st, "runner-a", "1")
	r := NewFromStore(st, DefaultTTL, logx.Nop(), true)
	act := testAction("k-epoch", "pr:gitea:myorg/app#1")
	var applied atomic.Int32

	outcome, _, err := r.DoPrepared(fctx, act,
		func(ctx context.Context) (any, error) {
			// 准备阶段期间控制面主动接管：执行 epoch 前进、旧执行体失租。
			if _, herr := st.TaskHandoff(context.Background(), claimed.ID, "runner-b", "ops"); herr != nil {
				return nil, herr
			}
			return "prepared", nil
		},
		func(ctx context.Context, prepared any, lease Lease) (Result, error) {
			applied.Add(1)
			return Result{Payload: []byte("zombie")}, nil
		})
	if !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("接管后僵尸应 ErrLeaseLost（被拒而非降级）: outcome=%v err=%v", outcome, err)
	}
	if applied.Load() != 0 {
		t.Fatalf("僵尸 apply 不得执行: %d", applied.Load())
	}

	// 接管方领取（新 epoch）后同 Key 正常施加。
	st.RunnerID = "runner-b"
	fresh, ok, cerr := st.ClaimNextPending(context.Background())
	if cerr != nil || !ok || fresh.ID != claimed.ID {
		t.Fatalf("接管方领取: ok=%v err=%v", ok, cerr)
	}
	nctx := storage.WithExecFence(context.Background(), storage.ExecFence{TaskID: fresh.ID, Epoch: fresh.ExecEpoch})
	outcome, res, err := r.Do(nctx, act, func(context.Context, Lease) (Result, error) {
		applied.Add(1)
		return Result{Payload: []byte("ok")}, nil
	})
	if err != nil || outcome != OutcomeApplied || string(res.Payload) != "ok" {
		t.Fatalf("接管方施加失败: outcome=%v res=%q err=%v", outcome, res.Payload, err)
	}
	if applied.Load() != 1 {
		t.Fatalf("apply 应只执行一次（接管方）: %d", applied.Load())
	}
	// 同 Key 重放：不再施加。
	outcome, res, err = r.Do(nctx, act, func(context.Context, Lease) (Result, error) {
		applied.Add(1)
		return Result{Payload: []byte("dup")}, nil
	})
	if err != nil || outcome != OutcomeReplayed || string(res.Payload) != "ok" || applied.Load() != 1 {
		t.Fatalf("重放语义失真: outcome=%v res=%q applied=%d err=%v", outcome, res.Payload, applied.Load(), err)
	}
}
