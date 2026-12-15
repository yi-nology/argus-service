package runner

// runner_botspec_test.go —— B3 画像 effort 档合并语义：profile effort 非空
// 覆盖 bot engine_params（「执行画像以 profile 为准」）；全空不注入。

import (
	"strings"
	"testing"

	"github.com/yi-nology/argus/internal/bot"
	"github.com/yi-nology/argus/internal/hprofile"
)

func TestEngineParamsJSONMerge(t *testing.T) {
	// 全空 → 不注入。
	if got := engineParamsJSON(nil, ""); got != "" {
		t.Fatalf("全空应空串: %q", got)
	}
	// bot 有 rules + effort，画像无 effort → 原样。
	p := &bot.EngineParams{Effort: "low", Rules: &bot.RuleSet{
		Rules: []bot.RuleEntry{{Path: "**/*", Rule: "r", MergeSystemRule: true}},
	}}
	got := engineParamsJSON(p, "")
	if !strings.Contains(got, `"effort":"low"`) || !strings.Contains(got, `"rules"`) {
		t.Fatalf("bot 参数应保留: %s", got)
	}
	// 画像 effort 覆盖（bot 原配置不被改写）。
	got = engineParamsJSON(p, "high")
	if !strings.Contains(got, `"effort":"high"`) {
		t.Fatalf("画像 effort 未覆盖: %s", got)
	}
	if p.Effort != "low" {
		t.Fatalf("bot 原配置被污染: %q", p.Effort)
	}
	// bot 无 engine_params + 画像 effort → 只出 effort。
	got = engineParamsJSON(nil, "medium")
	if got != `{"effort":"medium"}` {
		t.Fatalf("仅画像 effort: %s", got)
	}
}

func TestReviewBotSpecProfileEffort(t *testing.T) {
	cfg := bot.Config{
		SchemaVersion: "argus.bot/v1", Slug: "ocr-sec", Name: "安全岗",
		Role: bot.RoleSecurity, Harness: "ocr",
		EngineParams: &bot.EngineParams{Effort: "low"},
	}
	cfg.Normalize()
	it := reviewBotItem{cfg: cfg, version: 2, profile: &hprofile.Config{
		Execution: hprofile.Execution{Effort: "high", TimeoutSeconds: 300},
	}}
	spec := reviewBotSpec(it)
	if !strings.Contains(spec.EngineParamsJSON, `"effort":"high"`) {
		t.Fatalf("画像 effort 未进 spec: %q", spec.EngineParamsJSON)
	}
	if spec.TimeoutSeconds != 300 {
		t.Fatalf("画像 timeout 未生效: %d", spec.TimeoutSeconds)
	}
	// 无 profile：bot 自己的 effort 生效。
	it2 := reviewBotItem{cfg: cfg, version: 1}
	spec2 := reviewBotSpec(it2)
	if !strings.Contains(spec2.EngineParamsJSON, `"effort":"low"`) {
		t.Fatalf("bot effort 应生效: %q", spec2.EngineParamsJSON)
	}
}
