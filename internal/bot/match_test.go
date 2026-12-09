package bot

import "testing"

func TestTriggersMatchNormalizeAndValidate(t *testing.T) {
	cfg := Config{SchemaVersion: SchemaV1, Slug: "match-bot", Name: "match-bot",
		Role: RoleGeneral, Harness: "correctness"}
	cfg.Normalize()
	if cfg.Triggers.Match != MatchAny {
		t.Fatalf("空 match 应归一为 any，得到 %q", cfg.Triggers.Match)
	}
	if err := (Triggers{Match: "xor"}).Validate(); err == nil {
		t.Fatal("非法 match 应拒绝")
	}
	if err := (Triggers{Match: MatchAll, Paths: []string{"**/*.go"}}).Validate(); err != nil {
		t.Fatalf("合法 match 不应失败：%v", err)
	}
	if got := (Triggers{Match: MatchAll}).EffectiveMatch(); got != MatchAll {
		t.Fatalf("all 应生效，得到 %q", got)
	}
	if got := (Triggers{}).EffectiveMatch(); got != MatchAny {
		t.Fatalf("缺省应为 any，得到 %q", got)
	}
}
