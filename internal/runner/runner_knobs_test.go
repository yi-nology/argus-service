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
	"github.com/yi-nology/argus/internal/rpolicy"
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

// ---- #16 后半批次 4：ReviewPolicy 绑定层三层叠解析 ----

// seedBoundPolicy 建策略 → 发布 → 绑定坐标（返回 policy ID）。
func seedBoundPolicy(t *testing.T, store *storage.Store, slug, cfgJSON string, publish bool) string {
	t.Helper()
	ctx := context.Background()
	p := &storage.ReviewPolicy{
		TenantID: "default", ID: storage.NewReviewPolicyID(), Slug: slug,
		Name: "策略 " + slug, Status: rpolicy.StatusDraft,
		SchemaVersion: rpolicy.SchemaV1, ConfigJSON: cfgJSON, CreatedBy: "t",
	}
	if err := store.CreateReviewPolicy(ctx, p); err != nil {
		t.Fatalf("create policy: %v", err)
	}
	if publish {
		if _, err := store.PublishReviewPolicyVersion(ctx, p.ID, 0, cfgJSON, "", "t"); err != nil {
			t.Fatalf("publish: %v", err)
		}
	}
	if err := store.UpsertReviewPolicyBinding(ctx, storage.ReviewPolicyBindingUpsert{
		TenantID: "default", PolicyID: p.ID,
		Platform: "gitea", Owner: "acme", Repo: "web", CreatedBy: "t",
	}); err != nil {
		t.Fatalf("bind: %v", err)
	}
	return p.ID
}

func TestLoadTaskKnobsPolicyLayerThreeTier(t *testing.T) {
	r, store, ctx := knobsTestRunner(t)
	task := storage.NewTask(domain.TaskKindCodeReview, "gitea", "acme", "web", "1")
	cfg := `{"schema_version":"argus.review_policy/v1","slug":"strict","name":"s",` +
		`"severity_floor":"high","findings_cap":20,"report_mode":"both",` +
		`"report_template":"analyst","advisory":true,"min_impact_risk":"medium"}`
	seedBoundPolicy(t, store, "strict", cfg, true)

	// 层 2 单独生效（无 repo 覆盖）：policy 值全落
	k := r.loadTaskKnobs(ctx, task)
	if k.severityFloor != "high" || k.findingsCap != 20 ||
		k.reportMode != "both" || k.reportTemplate != "analyst" ||
		!k.advisory || k.minImpactRisk != "medium" {
		t.Fatalf("policy 层未生效: %+v", k)
	}
	if !strings.HasPrefix(k.policyAnchor, "strict@v") {
		t.Fatalf("快照锚失真: %q", k.policyAnchor)
	}

	// 层 3 repo 热修覆盖 policy（repo 优先——信任分层红线）
	seedRepoSetting(t, store, "gitea", "acme", "web",
		`{"severity_floor":"critical","findings_cap":5}`)
	k = r.loadTaskKnobs(ctx, task)
	if k.severityFloor != "critical" || k.findingsCap != 5 {
		t.Fatalf("repo 应覆盖 policy: %+v", k)
	}
	// repo 未设置的维度仍取 policy（分维度叠加而非整体替换）
	if k.reportMode != "both" || !k.advisory || k.minImpactRisk != "medium" {
		t.Fatalf("repo 未设维度应保持 policy 值: %+v", k)
	}
}

func TestLoadTaskKnobsPolicyTrustAnchorDegrade(t *testing.T) {
	r, store, ctx := knobsTestRunner(t)
	task := storage.NewTask(domain.TaskKindCodeReview, "gitea", "acme", "web", "1")
	cfg := `{"schema_version":"argus.review_policy/v1","slug":"ghost","name":"g",` +
		`"severity_floor":"high"}`
	// 未发布绑定 → 信任锚 fail-open 降级默认（绑定层是增强面）
	seedBoundPolicy(t, store, "ghost", cfg, false)

	k := r.loadTaskKnobs(ctx, task)
	if k.severityFloor != "" || k.findingsCap != 0 || k.policyAnchor != "" {
		t.Fatalf("未发布绑定应降级默认: %+v", k)
	}

	// 无绑定坐标 → 同样默认
	task2 := storage.NewTask(domain.TaskKindCodeReview, "gitea", "acme", "other", "1")
	k2 := r.loadTaskKnobs(ctx, task2)
	if k2.policyAnchor != "" {
		t.Fatalf("无绑定应无锚: %+v", k2)
	}
}

// #16 后半：快照锚反查器——同锚锁定版本不随当前绑定漂移（replay 接线由
// review_snapshot.go 的 if snap.PolicyAnchor 分支保证，此处聚焦反查器语义）。
func TestLoadAnchoredPolicyKnobsNoDrift(t *testing.T) {
	r, store, ctx := knobsTestRunner(t)
	task := storage.NewTask(domain.TaskKindCodeReview, "gitea", "acme", "web", "1")

	// 首轮：策略 v1（advisory=false, minImpactRisk=low）
	cfgV1 := `{"schema_version":"argus.review_policy/v1","slug":"strict","name":"s",` +
		`"severity_floor":"high","advisory":false,"min_impact_risk":"low"}`
	policyID := seedBoundPolicy(t, store, "strict", cfgV1, true)
	k1 := r.loadTaskKnobs(ctx, task)
	if k1.advisory || k1.minImpactRisk != "low" || k1.policyAnchor == "" {
		t.Fatalf("首轮 policy 层失真: %+v", k1)
	}
	anchor := k1.policyAnchor // strict@v1

	// 运维变更：发布 v2（advisory=true, minImpactRisk=high）——当前解析会漂移
	cfgV2 := `{"schema_version":"argus.review_policy/v1","slug":"strict","name":"s",` +
		`"severity_floor":"high","advisory":true,"min_impact_risk":"high"}`
	if _, err := store.PublishReviewPolicyVersion(ctx, policyID, 1, cfgV2, "v2", "t"); err != nil {
		t.Fatalf("publish v2: %v", err)
	}
	k2 := r.loadTaskKnobs(ctx, task)
	if !k2.advisory || k2.minImpactRisk != "high" {
		t.Fatalf("当前解析应反映 v2: %+v", k2)
	}

	// 锚反查：冻结 v1 独有维度（不随 v2 漂移）
	pk := loadAnchoredPolicyKnobs(r, ctx, anchor)
	if pk == nil {
		t.Fatal("锚反查应命中")
	}
	if pk.Advisory || pk.MinImpactRisk != "low" {
		t.Fatalf("锚应锁定 v1 独有维度: %+v", pk)
	}
	if pk.Anchor != anchor {
		t.Fatalf("锚标识失真: got %q want %q", pk.Anchor, anchor)
	}

	// 坏锚/不存在版本 → nil（调用方降级）
	if got := loadAnchoredPolicyKnobs(r, ctx, "no-at-sign"); got != nil {
		t.Fatalf("坏锚应 nil, got %+v", got)
	}
	if got := loadAnchoredPolicyKnobs(r, ctx, "strict@v99"); got != nil {
		t.Fatalf("不存在版本应 nil, got %+v", got)
	}
}

// P2-3②：repo 层可把 policy 的 findings_cap 热修回 0（0=不封顶）——
// 0 曾被 Parse 400 拒，三层叠的「回退不封顶」维度不可表达。
func TestLoadTaskKnobsFindingsCapClearToZero(t *testing.T) {
	r, store, ctx := knobsTestRunner(t)
	task := storage.NewTask(domain.TaskKindCodeReview, "gitea", "acme", "web", "1")
	cfg := `{"schema_version":"argus.review_policy/v1","slug":"cap","name":"s",` +
		`"findings_cap":20}`
	seedBoundPolicy(t, store, "cap", cfg, true)
	if k := r.loadTaskKnobs(ctx, task); k.findingsCap != 20 {
		t.Fatalf("policy 层应 20, got %d", k.findingsCap)
	}
	seedRepoSetting(t, store, "gitea", "acme", "web", `{"findings_cap":0}`)
	if k := r.loadTaskKnobs(ctx, task); k.findingsCap != 0 {
		t.Fatalf("repo findings_cap=0 应覆盖 policy 的 20, got %d", k.findingsCap)
	}
}
