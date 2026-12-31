package reviewflow

import "testing"

func TestWhenMatchNormalizeAndValidate(t *testing.T) {
	if got := (When{}).EffectiveMatch(); got != MatchAll {
		t.Fatalf("when 缺省应为 all（存量 AND 语义），得到 %q", got)
	}
	if err := (When{Match: "xor"}).Validate(); err == nil {
		t.Fatal("非法 when.match 应拒绝")
	}
	if err := (When{Match: MatchAny, Paths: []string{"**/*.go"}}).Validate(); err != nil {
		t.Fatalf("合法 when.match 不应失败：%v", err)
	}
	cfg := Config{SchemaVersion: SchemaV1, Slug: "wf", Name: "wf", Steps: []Step{
		{ID: "a", Bot: "b", When: When{Match: MatchAny}},
	}}
	cfg.Normalize()
	if cfg.Steps[0].When.EffectiveMatch() != MatchAny {
		t.Fatal("Normalize 后 when.match 应保留 any")
	}
}

func TestLimitsMaxTokensPerStep(t *testing.T) {
	base := Config{SchemaVersion: SchemaV1, Slug: "wf-tok", Name: "wf-tok",
		Steps: []Step{{ID: "a", Bot: "bot-a"}}}
	ok := base
	ok.Limits.MaxTokensPerStep = 1000
	if err := ok.Validate(); err != nil {
		t.Fatalf("合法步骤预算不应失败：%v", err)
	}
	small := base
	small.Limits.MaxTokensPerStep = MinTokensPerStep - 1
	if err := small.Validate(); err == nil {
		t.Fatal("低于下限应拒绝")
	}
	huge := base
	huge.Limits.MaxTokensPerStep = MaxTokensPerStep + 1
	if err := huge.Validate(); err == nil {
		t.Fatal("超过上限应拒绝")
	}
}

// TestNormalizeKeepInvalidMatchForValidate 非法 when.match 不得在 Normalize 中
// 被静默改写为 all（否则 Validate 永远看不到原值，ANY 误写会导致条件从 OR 变 AND）。
func TestNormalizeKeepInvalidMatchForValidate(t *testing.T) {
	cfg := Config{SchemaVersion: SchemaV1, Slug: "wf-bad-match", Name: "wf",
		Steps: []Step{{ID: "a", Bot: "bot-a", When: When{Match: "ANY", Paths: []string{"**/*.go"}}}}}
	cfg.Normalize()
	if cfg.Steps[0].When.Match != "ANY" {
		t.Fatalf("Normalize 不应改写非法 match: %q", cfg.Steps[0].When.Match)
	}
	if err := cfg.Validate(); err == nil {
		t.Fatal("非法 when.match 必须被 Validate 拒绝")
	}
}
