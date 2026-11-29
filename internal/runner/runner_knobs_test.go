package runner

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/oekit/logx"

	"github.com/yi-nology/argus/internal/config"
	"github.com/yi-nology/argus/internal/domain"
	"github.com/yi-nology/argus/internal/plugin"
	"github.com/yi-nology/argus/internal/storage"
	"github.com/yi-nology/argus/internal/worker"
)

func knobsTestRunner(t *testing.T) (*Runner, *storage.Store, context.Context) {
	t.Helper()
	store, err := storage.Open(filepath.Join(t.TempDir(), "knobs.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	cfg := &config.Config{
		RepoMonthlyTokenBudget: 0, // 全局关
		TaskTokenBudget:        400_000,
		MaxDiffChars:           120_000,
	}
	r := &Runner{Cfg: cfg, Log: logx.Nop(), Store: store}
	return r, store, context.Background()
}

func seedRepoSetting(t *testing.T, store *storage.Store, platform, owner, repo, body string) {
	t.Helper()
	if err := store.UpsertRepoSetting(context.Background(), &storage.RepoSetting{
		Platform: platform, Owner: owner, Repo: repo,
		SettingsJSON: body, UpdatedAt: time.Now(),
	}); err != nil {
		t.Fatalf("UpsertRepoSetting: %v", err)
	}
}

func TestLoadTaskKnobsOverride(t *testing.T) {
	r, store, ctx := knobsTestRunner(t)
	task := storage.NewTask(domain.TaskKindCodeReview, "gitea", "acme", "web", "1")
	seedRepoSetting(t, store, "gitea", "acme", "web",
		`{"monthly_token_budget": 5000000, "task_token_budget": 800000, "max_diff_chars": 200000}`)

	k := r.loadTaskKnobs(ctx, task)
	if k.monthlyBudget != 5_000_000 || k.taskTokenBudget != 800_000 || k.maxDiffChars != 200_000 {
		t.Fatalf("覆盖未生效: %+v", k)
	}
}

func TestLoadTaskKnobsDefaultsAndPartial(t *testing.T) {
	r, store, ctx := knobsTestRunner(t)
	// 无覆盖行 → 全局默认。
	plain := storage.NewTask(domain.TaskKindCodeReview, "gitea", "acme", "api", "1")
	k := r.loadTaskKnobs(ctx, plain)
	if k.monthlyBudget != 0 || k.taskTokenBudget != 400_000 || k.maxDiffChars != 120_000 {
		t.Fatalf("默认态不符: %+v", k)
	}
	// 部分覆盖：未覆盖旋钮落全局值。
	seedRepoSetting(t, store, "gitea", "acme", "api", `{"max_diff_chars": 200000}`)
	k = r.loadTaskKnobs(ctx, plain)
	if k.maxDiffChars != 200_000 || k.taskTokenBudget != 400_000 || k.monthlyBudget != 0 {
		t.Fatalf("部分覆盖合并错: %+v", k)
	}
	// 落库值损坏（绕过 service 校验直写）→ 降级默认，不阻断任务。
	seedRepoSetting(t, store, "gitea", "acme", "broken", `not-json`)
	broken := storage.NewTask(domain.TaskKindCodeReview, "gitea", "acme", "broken", "1")
	k = r.loadTaskKnobs(ctx, broken)
	if k.taskTokenBudget != 400_000 || k.maxDiffChars != 120_000 {
		t.Fatalf("损坏配置未降级默认: %+v", k)
	}
}

// TestRepoBudgetGateUsesRepoKnob 月度预算闸吃按仓覆盖值：全局预算关闭
// （RepoMonthlyTokenBudget=0）时，仓库覆盖 monthly_token_budget=1 仍开启闸——
// 同仓已消耗 1 token（done 口径）的新任务被拦截落 failed。
func TestRepoBudgetGateUsesRepoKnob(t *testing.T) {
	r, store, ctx := knobsTestRunner(t)

	// 前置：同仓记 1 token 的 done 任务（claim→fenced 终态，归属凭据成立）。
	done := storage.NewTask(domain.TaskKindCodeReview, "gitea", "acme", "web", "1")
	if err := store.CreateTask(ctx, done); err != nil {
		t.Fatal(err)
	}
	q := &worker.StoreQueue{Store: store}
	if _, ok, err := q.ClaimNextPending(ctx); err != nil || !ok {
		t.Fatalf("claim done 前置: ok=%v err=%v", ok, err)
	}
	if _, err := store.FinishTaskFenced(ctx, done.ID, storage.StatusDone,
		"approve", "", "", "", 1, 0); err != nil {
		t.Fatalf("done 前置: %v", err)
	}

	// 无覆盖（全局预算关）→ 不拦截。
	target := storage.NewTask(domain.TaskKindCodeReview, "gitea", "acme", "web", "2")
	if err := store.CreateTask(ctx, target); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := q.ClaimNextPending(ctx); err != nil || !ok {
		t.Fatalf("claim target: ok=%v err=%v", ok, err)
	}
	if intercepted, _ := r.budgetGate(ctx, target, r.loadTaskKnobs(ctx, target), 0); intercepted {
		t.Fatal("全局关 + 无覆盖不应拦截")
	}

	// 仓库覆盖 monthly=1：loadTaskKnobs 合并出生效预算 1，已用 1 ≥ 1 → 拦截。
	seedRepoSetting(t, store, "gitea", "acme", "web", `{"monthly_token_budget": 1}`)
	knobs := r.loadTaskKnobs(ctx, target)
	if knobs.monthlyBudget != 1 {
		t.Fatalf("合并生效预算应为 1: %+v", knobs)
	}
	if intercepted, _ := r.budgetGate(ctx, target, knobs, 0); !intercepted {
		t.Fatal("按仓覆盖预算应拦截（used=1 >= budget=1）")
	}
	row, err := store.GetTask(ctx, target.ID)
	if err != nil {
		t.Fatal(err)
	}
	if row.Status != storage.StatusFailed || !strings.Contains(row.FailReason, "预算已耗尽") {
		t.Fatalf("拦截终态错: status=%s fail=%s", row.Status, row.FailReason)
	}
}

// TestLoadTaskKnobsEffortG7 G7 effort 接线（实测断链回归钉）：预算倍率
// low×0.5 / strict×2 生效；仅显式设置时进 knobs（空 = 未设置，采样数落
// manifest 缺省，不与插件声明的 reviewN 抢覆盖）。
func TestLoadTaskKnobsEffortG7(t *testing.T) {
	r, store, ctx := knobsTestRunner(t)
	seedRepoSetting(t, store, "gitea", "acme", "web", `{"effort":"strict","task_token_budget":100000}`)
	k := r.loadTaskKnobs(ctx, storage.NewTask(domain.TaskKindCodeReview, "gitea", "acme", "web", "1"))
	if k.effort != "strict" {
		t.Fatalf("effort = %q，期望 strict", k.effort)
	}
	if k.taskTokenBudget != 200_000 {
		t.Fatalf("strict 预算应 ×2 = 200000, got %d", k.taskTokenBudget)
	}

	seedRepoSetting(t, store, "gitea", "acme", "api", `{"effort":"low","task_token_budget":100000}`)
	k2 := r.loadTaskKnobs(ctx, storage.NewTask(domain.TaskKindCodeReview, "gitea", "acme", "api", "1"))
	if k2.taskTokenBudget != 50_000 {
		t.Fatalf("low 预算应 ×0.5 = 50000, got %d", k2.taskTokenBudget)
	}

	// 未设置 effort：不进 knobs（采样覆盖通道保持关闭）。
	k3 := r.loadTaskKnobs(ctx, storage.NewTask(domain.TaskKindCodeReview, "gitea", "acme", "bare", "1"))
	if k3.effort != "" {
		t.Fatalf("未设置 effort 应为空串, got %q", k3.effort)
	}
	if k3.taskTokenBudget != 400_000 {
		t.Fatalf("无 effort 预算应保持全局 400000, got %d", k3.taskTokenBudget)
	}
}

// TestResolveEffortAdaptive adaptive 按 diff 体量自选（≥300 改动行或 ≥20 文件
// 即 strict）；非 adaptive 原样返回。
func TestResolveEffortAdaptive(t *testing.T) {
	small := &plugin.DiffContext{Files: []plugin.DiffFile{
		{Path: "a.go", Additions: 10, Deletions: 5},
	}}
	big := &plugin.DiffContext{Files: []plugin.DiffFile{
		{Path: "a.go", Additions: 250, Deletions: 100},
	}}
	manyFiles := &plugin.DiffContext{}
	for i := 0; i < 20; i++ {
		manyFiles.Files = append(manyFiles.Files, plugin.DiffFile{Path: "f.go", Additions: 1})
	}
	if got := resolveEffort("adaptive", small); got != "standard" {
		t.Fatalf("小体量 adaptive 应 standard, got %q", got)
	}
	if got := resolveEffort("adaptive", big); got != "strict" {
		t.Fatalf("大体量 adaptive 应 strict, got %q", got)
	}
	if got := resolveEffort("adaptive", manyFiles); got != "strict" {
		t.Fatalf("多文件 adaptive 应 strict, got %q", got)
	}
	if got := resolveEffort("adaptive", nil); got != "standard" {
		t.Fatalf("无 diff 应 standard, got %q", got)
	}
	for _, v := range []string{"low", "standard", "strict"} {
		if got := resolveEffort(v, big); got != v {
			t.Fatalf("%q 应原样返回, got %q", v, got)
		}
	}
}
