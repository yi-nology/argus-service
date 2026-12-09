// hprofile_runner_test.go —— Bot 引用 HarnessProfile 的运行时语义：
// 画像生效（覆盖 bot.execution）、缺失/未发布/harness 不匹配 fail-closed、
// 快照冻结 profile 版本。
package runner

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/yi-nology/argus/internal/bot"
	"github.com/yi-nology/argus/internal/domain"
	"github.com/yi-nology/argus/internal/hprofile"
	"github.com/yi-nology/argus/internal/plugin"
	"github.com/yi-nology/argus/internal/storage"
)

// publishHarnessProfile 创建并发布一个 profile（v1 = 慢画像，v2+ 可覆盖）。
func publishHarnessProfile(t *testing.T, st *storage.Store, ctx context.Context,
	slug, harness string, timeoutSeconds, reviewN int) *storage.HarnessProfile {
	t.Helper()
	cfg := hprofile.Config{
		SchemaVersion: hprofile.SchemaV1,
		Slug:          slug,
		Name:          slug,
		Harness:       harness,
		Execution:     hprofile.Execution{TimeoutSeconds: timeoutSeconds, Sandbox: bot.SandboxReadonly, MaxReviewN: reviewN},
	}
	cfg.Normalize()
	if err := cfg.Validate(); err != nil {
		t.Fatalf("profile 配置非法: %v", err)
	}
	hp := storage.NewHarnessProfile("tester")
	hp.Slug = cfg.Slug
	hp.Name = cfg.Name
	hp.Harness = cfg.Harness
	rawExec, _ := json.Marshal(cfg.Execution)
	hp.ExecutionJSON = string(rawExec)
	hp.SchemaVersion = cfg.SchemaVersion
	if err := st.CreateHarnessProfile(ctx, hp); err != nil {
		t.Fatal(err)
	}
	rawCfg, _ := json.Marshal(cfg)
	v, err := st.PublishHarnessProfileVersion(ctx, hp.ID, 0, string(rawCfg), "", "tester")
	if err != nil || v.Version != 1 {
		t.Fatalf("publish profile: %v %+v", err, v)
	}
	return hp
}

func createRunnerBotWithProfile(t *testing.T, st *storage.Store, ctx context.Context,
	slug, profile string) *storage.ReviewBot {
	t.Helper()
	rb := createRunnerBot(t, st, ctx, slug, bot.ExecutionNative, bot.GateAdvisory)
	// 引用 profile：改工作副本 + 重新发布 v2（版本快照不可变）。
	cfg := bot.Config{
		SchemaVersion: bot.SchemaV1, Slug: slug, Name: slug, Role: bot.RoleGeneral,
		Harness: "correctness", ExecutionMode: bot.ExecutionNative, GateMode: bot.GateAdvisory,
		Instructions: "检查正确性。",
		Triggers:     bot.Triggers{Paths: []string{"**/*.go"}, Match: bot.MatchAny},
		Execution:    bot.Execution{TimeoutSeconds: 120, Sandbox: bot.SandboxReadonly, MaxReviewN: 1},
	}
	if profile != "" {
		cfg.HarnessProfile = profile
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	cur, err := st.GetReviewBot(ctx, rb.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.PublishReviewBotVersion(ctx, rb.ID, cur.CurrentVersion, string(raw), "", "tester"); err != nil {
		t.Fatal(err)
	}
	return rb
}

// profile 生效：执行画像整体替换 bot.execution（超时/采样来自 profile）。
func TestBotProfileAppliesExecution(t *testing.T) {
	r, st := botRunnerService(t)
	ctx := context.Background()
	publishHarnessProfile(t, st, ctx, "slow-codex", "correctness", 1800, 2)
	createRunnerBotWithProfile(t, st, ctx, "prof-bot", "slow-codex")
	bindRunnerBot(t, st, ctx, mustBotID(t, st, "prof-bot"), "prof")

	pr := &plugin.PRContext{Platform: "github", Owner: "acme", Repo: "prof"}
	_, plan, err := r.resolveReviewBots(ctx, nil, pr, botTestDiff(), taskKnobs{})
	if err != nil || plan == nil || len(plan.Selections) != 1 {
		t.Fatalf("resolve: err=%v plan=%+v", err, plan)
	}
	if got := plan.Selections[0].Reg.Manifest.Timeout.String(); got != "30m0s" {
		t.Fatalf("profile 超时应生效（30m），得到 %s", got)
	}
	if got := plan.Selections[0].Reg.Manifest.ReviewN; got != 2 {
		t.Fatalf("profile 采样应生效（2），得到 %d", got)
	}
}

// fail-closed：profile 缺失 / harness 不匹配 → 解析失败，任务不静默回退。
func TestBotProfileFailClosed(t *testing.T) {
	r, st := botRunnerService(t)
	ctx := context.Background()
	createRunnerBotWithProfile(t, st, ctx, "ghost-ref", "no-such-profile")
	bindRunnerBot(t, st, ctx, mustBotID(t, st, "ghost-ref"), "ghost")
	pr := &plugin.PRContext{Platform: "github", Owner: "acme", Repo: "ghost"}
	if _, _, err := r.resolveReviewBots(ctx, nil, pr, botTestDiff(), taskKnobs{}); err == nil ||
		!strings.Contains(err.Error(), "no-such-profile") {
		t.Fatalf("缺失 profile 应 fail-closed：%v", err)
	}

	// harness 不匹配：profile 绑在其他 harness 上。
	publishHarnessProfile(t, st, ctx, "wrong-harness", "other-harness", 900, 1)
	createRunnerBotWithProfile(t, st, ctx, "mismatch-bot", "wrong-harness")
	bindRunnerBot(t, st, ctx, mustBotID(t, st, "mismatch-bot"), "mismatch")
	pr2 := &plugin.PRContext{Platform: "github", Owner: "acme", Repo: "mismatch"}
	if _, _, err := r.resolveReviewBots(ctx, nil, pr2, botTestDiff(), taskKnobs{}); err == nil ||
		!strings.Contains(err.Error(), "绑定在") {
		t.Fatalf("harness 不匹配应 fail-closed：%v", err)
	}
}

// 快照冻结：同 head 重试用 profile v1 画像；head 变化重解析到 v2。
func TestBotProfileSnapshotFreezesVersion(t *testing.T) {
	r, st := botRunnerService(t)
	ctx := context.Background()
	hp := publishHarnessProfile(t, st, ctx, "freeze-codex", "correctness", 1800, 2)
	createRunnerBotWithProfile(t, st, ctx, "freeze-bot", "freeze-codex")
	bindRunnerBot(t, st, ctx, mustBotID(t, st, "freeze-bot"), "freeze")
	task := storage.NewTask(domain.TaskKindCodeReview, "github", "acme", "freeze", "1")
	task.HeadSHA = "sha-1"
	if err := st.CreateTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	pr := &plugin.PRContext{Platform: "github", Owner: "acme", Repo: "freeze", HeadSHA: "sha-1"}
	_, plan, err := r.resolveReviewBots(ctx, task, pr, botTestDiff(), taskKnobs{})
	if err != nil || plan == nil || len(plan.Selections) != 1 {
		t.Fatalf("首次解析: %v", err)
	}
	if plan.Bots[0].ProfileSlug != "freeze-codex" || plan.Bots[0].ProfileVersion != 1 {
		t.Fatalf("计划应记录 profile 锚点：%+v", plan.Bots[0])
	}

	// profile 升版到 v2（更短超时/采样 1）。
	cfg := hprofile.Config{
		SchemaVersion: hprofile.SchemaV1, Slug: "freeze-codex", Name: "freeze-codex",
		Harness:   "correctness",
		Execution: hprofile.Execution{TimeoutSeconds: 300, Sandbox: bot.SandboxReadonly, MaxReviewN: 1},
	}
	cfg.Normalize()
	raw, _ := json.Marshal(cfg)
	cur, _ := st.GetHarnessProfile(ctx, hp.ID)
	if _, err := st.PublishHarnessProfileVersion(ctx, cur.ID, cur.CurrentVersion, string(raw), "", "tester"); err != nil {
		t.Fatal(err)
	}

	// 同 head 重试：快照冻结 v1（30m/2）。
	task2, err := st.GetTask(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	_, plan2, err := r.resolveReviewBots(ctx, task2, pr, botTestDiff(), taskKnobs{})
	if err != nil || plan2 == nil {
		t.Fatalf("重试解析: %v", err)
	}
	if got := plan2.Selections[0].Reg.Manifest.Timeout.String(); got != "30m0s" {
		t.Fatalf("重试应冻结 profile v1 超时（30m），得到 %s", got)
	}
	// head 变化 → 重解析到 v2（5m/1）。
	pr2 := &plugin.PRContext{Platform: "github", Owner: "acme", Repo: "freeze", HeadSHA: "sha-2"}
	_, plan3, err := r.resolveReviewBots(ctx, task2, pr2, botTestDiff(), taskKnobs{})
	if err != nil || plan3 == nil {
		t.Fatalf("head 变化解析: %v", err)
	}
	if got := plan3.Selections[0].Reg.Manifest.Timeout.String(); got != "5m0s" {
		t.Fatalf("head 变化应重解析到 profile v2（5m），得到 %s", got)
	}
}

// mustBotID slug → bot ID（测试装配辅助）。
func mustBotID(t *testing.T, st *storage.Store, slug string) string {
	t.Helper()
	ctx := context.Background()
	rb, err := st.GetReviewBotBySlug(ctx, slug)
	if err != nil {
		t.Fatal(err)
	}
	return rb.ID
}
