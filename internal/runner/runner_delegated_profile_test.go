// runner_delegated_profile_test.go —— #289 完整 delegated 模式执行画像与引擎参数回归测试。

package runner

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/yi-nology/argus/internal/bot"
	"github.com/yi-nology/argus/internal/hprofile"
	"github.com/yi-nology/argus/internal/plugin"
	"github.com/yi-nology/argus/internal/storage"
)

func publishProfileWithEffort(t *testing.T, st *storage.Store, ctx context.Context,
	slug, harness, effort string, timeoutSeconds, reviewN int) {
	t.Helper()
	cfg := hprofile.Config{
		SchemaVersion: hprofile.SchemaV1, Slug: slug, Name: slug, Harness: harness,
		Execution: hprofile.Execution{TimeoutSeconds: timeoutSeconds, Sandbox: bot.SandboxReadonly,
			MaxReviewN: reviewN, Effort: effort},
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
	if _, err := st.PublishHarnessProfileVersion(ctx, hp.ID, 0, string(rawCfg), "", "tester"); err != nil {
		t.Fatal(err)
	}
}

func publishDelegatedBotWithProfile(t *testing.T, st *storage.Store, ctx context.Context,
	slug, profile string, ep *bot.EngineParams) *storage.ReviewBot {
	t.Helper()
	rb := createRunnerBot(t, st, ctx, slug, bot.ExecutionDelegated, bot.GateAdvisory)
	cfg := bot.Config{
		SchemaVersion: bot.SchemaV1, Slug: slug, Name: slug, Role: bot.RoleGeneral,
		Harness: "correctness", ExecutionMode: bot.ExecutionDelegated, GateMode: bot.GateAdvisory,
		Instructions: "检查正确性。", HarnessProfile: profile, EngineParams: ep,
		Triggers:  bot.Triggers{Paths: []string{"**/*.go"}, Match: bot.MatchAny},
		Execution: bot.Execution{TimeoutSeconds: 120, Sandbox: bot.SandboxReadonly, MaxReviewN: 1},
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

// #289：delegated 计划必须吃 profile 执行画像（timeout/max_review_n/effort）
// 并转发 Bot EngineParams（ArtifactBotEngineParams）。
func TestDelegatedPlanUsesProfileAndEngineParams(t *testing.T) {
	r, st := botRunnerService(t)
	ctx := context.Background()
	publishProfileWithEffort(t, st, ctx, "deleg-prof", "correctness", bot.EffortLow, 1800, 2)
	ep := &bot.EngineParams{
		Effort: bot.EffortHigh,
		Rules:  &bot.RuleSet{Include: []string{"**/*.go"}, Rules: []bot.RuleEntry{{Path: "**/*.go", Rule: "检查边界条件"}}},
	}
	publishDelegatedBotWithProfile(t, st, ctx, "deleg-bot", "deleg-prof", ep)
	bindRunnerBot(t, st, ctx, mustBotID(t, st, "deleg-bot"), "deleg")

	pr := &plugin.PRContext{Platform: "github", Owner: "acme", Repo: "deleg"}
	_, plan, err := r.resolveReviewBots(ctx, nil, pr, botTestDiff(), taskKnobs{})
	if err != nil || plan == nil || !plan.Delegated {
		t.Fatalf("delegated 计划解析失败：err=%v plan=%+v", err, plan)
	}
	if got := plan.Artifacts[plugin.ArtifactBotTimeoutSeconds]; got != "1800" {
		t.Fatalf("delegated 应采用 profile timeout 1800，得到 %q", got)
	}
	if got := plan.Artifacts[plugin.ArtifactBotReviewN]; got != "2" {
		t.Fatalf("delegated 应采用 profile max_review_n 2，得到 %q", got)
	}
	rawEP := plan.Artifacts[plugin.ArtifactBotEngineParams]
	if rawEP == "" {
		t.Fatal("delegated 计划应转发 ArtifactBotEngineParams")
	}
	var gotEP bot.EngineParams
	if err := json.Unmarshal([]byte(rawEP), &gotEP); err != nil {
		t.Fatalf("engine params JSON 非法：%q err=%v", rawEP, err)
	}
	if gotEP.Effort != bot.EffortLow {
		t.Fatalf("profile effort 应覆盖 bot effort（low），得到 %q", gotEP.Effort)
	}
	if gotEP.Rules == nil || len(gotEP.Rules.Rules) != 1 || !strings.Contains(gotEP.Rules.Rules[0].Rule, "边界") {
		t.Fatalf("bot engine_params.rules 应保留：%+v", gotEP.Rules)
	}
}
