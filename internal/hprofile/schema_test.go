package hprofile

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/yi-nology/argus/internal/bot"
)

func validConfig() Config {
	return Config{
		SchemaVersion: SchemaV1,
		Slug:          "codex-longrun",
		Name:          "Codex 长跑画像",
		Description:   "大 PR 慢审查",
		Harness:       "codex",
		Execution:     Execution{TimeoutSeconds: 1800, Sandbox: bot.SandboxReadonly, MaxReviewN: 2},
	}
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return b
}

func TestParseConfigAndValidate(t *testing.T) {
	cfg, err := ParseConfig(mustJSON(t, validConfig()))
	if err != nil {
		t.Fatalf("ParseConfig: %v", err)
	}
	if cfg.Slug != "codex-longrun" || cfg.Harness != "codex" || cfg.Execution.MaxReviewN != 2 {
		t.Fatalf("解析失真：%+v", cfg)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("合法配置不应失败：%v", err)
	}
}

func TestParseConfigRejects(t *testing.T) {
	valid := mustJSON(t, validConfig())
	cases := []struct {
		name string
		raw  []byte
		want string
	}{
		{"empty", nil, "配置为空"},
		{"oversize", []byte(strings.Repeat("a", MaxConfigBytes+1)), "字节上限"},
		// append 到 valid[:len-1] 可能复用底层数组——先复制再截断，避免污染
		// 后续用例（bot schema_test 的同型教训）。
		{"unknown field", append(append([]byte{}, valid[:len(valid)-1]...), []byte(`,"bogus":1}`)...), "unknown field"},
		{"trailing", append(append([]byte{}, valid...), []byte(`{}`)...), "尾随内容"},
		{"bad schema", mustJSON(t, func() Config { c := validConfig(); c.SchemaVersion = "v2"; return c }()), "schema_version"},
		{"bad slug", mustJSON(t, func() Config { c := validConfig(); c.Slug = "X"; return c }()), "slug 非法"},
		{"empty name", mustJSON(t, func() Config { c := validConfig(); c.Name = " "; return c }()), "name 不能为空"},
		{"empty harness", mustJSON(t, func() Config { c := validConfig(); c.Harness = ""; return c }()), "harness 不能为空"},
		{"timeout bounds", mustJSON(t, func() Config {
			c := validConfig()
			c.Execution.TimeoutSeconds = 10
			return c
		}()), "timeout_seconds"},
		{"review_n bounds", mustJSON(t, func() Config {
			c := validConfig()
			c.Execution.MaxReviewN = 9
			return c
		}()), "max_review_n"},
		{"sandbox vocab", mustJSON(t, func() Config {
			c := validConfig()
			c.Execution.Sandbox = "root"
			return c
		}()), "sandbox 非法"},
		{"model format", mustJSON(t, func() Config { c := validConfig(); c.Model = "a..b"; return c }()), "model 非法"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ParseConfig(tc.raw); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("期望错误含 %q，得到 %v", tc.want, err)
			}
		})
	}
}

func TestNormalizeTrims(t *testing.T) {
	cfg := Config{
		SchemaVersion: " " + SchemaV1 + " ", Slug: " p ", Name: " n ", Harness: " h ",
		Model: " m ", Execution: Execution{Sandbox: " readonly "},
	}
	cfg.Normalize()
	if cfg.Slug != "p" || cfg.Name != "n" || cfg.Harness != "h" || cfg.Model != "m" ||
		cfg.Execution.Sandbox != "readonly" || cfg.SchemaVersion != SchemaV1 {
		t.Fatalf("Normalize 未 trim：%+v", cfg)
	}
}

func TestEffectiveFallbacks(t *testing.T) {
	var zero Execution
	if got := zero.EffectiveTimeoutSeconds(); got != bot.DefaultTimeoutSeconds {
		t.Fatalf("零值超时应回落部署缺省：%d", got)
	}
	if got := zero.EffectiveSandbox(); got != bot.SandboxReadonly {
		t.Fatalf("零值沙箱应回落 readonly：%q", got)
	}
	if got := zero.EffectiveMaxReviewN(); got != 1 {
		t.Fatalf("零值采样应回落 1：%d", got)
	}
	custom := Execution{TimeoutSeconds: 600, Sandbox: bot.SandboxReadonly, MaxReviewN: 3}
	if got := custom.EffectiveTimeoutSeconds(); got != 600 {
		t.Fatalf("显式值应生效：%d", got)
	}
	if got := custom.EffectiveMaxReviewN(); got != 3 {
		t.Fatalf("显式采样应生效：%d", got)
	}
}

func TestSlugAndStatusHelpers(t *testing.T) {
	if !IsValidSlug("codex-longrun") || IsValidSlug("X") || IsValidSlug("") {
		t.Fatal("IsValidSlug 判定失真")
	}
	if !IsValidStatus(StatusPublished) || IsValidStatus("running") {
		t.Fatal("IsValidStatus 判定失真")
	}
	if len(StatusKeys()) != 3 {
		t.Fatalf("状态词表失真：%v", StatusKeys())
	}
}

// B3 专岗画像：execution.effort 词表（与 bot.EngineParams.Effort 同源）。
func TestEffortVocab(t *testing.T) {
	for _, e := range bot.EffortKeys() {
		c := validConfig()
		c.Execution.Effort = e
		if err := c.Validate(); err != nil {
			t.Fatalf("合法 effort %q 被拒: %v", e, err)
		}
	}
	bad := validConfig()
	bad.Execution.Effort = "ultra"
	if err := bad.Validate(); err == nil || !strings.Contains(err.Error(), "effort 非法") {
		t.Fatalf("词表外 effort 应拒: %v", err)
	}
	// ParseConfig 端到端（含 normalize trim）。
	c, err := ParseConfig(mustJSON(t, func() Config {
		v := validConfig()
		v.Execution.Effort = " high "
		return v
	}()))
	if err != nil {
		t.Fatal(err)
	}
	c.Normalize()
	if c.Execution.Effort != "high" {
		t.Fatalf("normalize 未 trim: %q", c.Execution.Effort)
	}
}
