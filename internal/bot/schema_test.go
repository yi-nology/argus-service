package bot

import (
	"encoding/json"
	"strings"
	"testing"
)

func validConfig(t *testing.T) Config {
	t.Helper()
	cfg := Config{
		SchemaVersion: SchemaV1,
		Slug:          "go-expert",
		Name:          "Go 并发专家",
		Role:          RoleGoConcurrency,
		Harness:       "codex",
		ExecutionMode: ExecutionNative,
		GateMode:      GateBlocking,
		Instructions:  "检查 goroutine 泄漏与 context 取消。",
		Execution:     Execution{TimeoutSeconds: 900, Sandbox: SandboxReadonly, MaxReviewN: 1},
	}
	cfg.Normalize()
	return cfg
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return b
}

func TestParseConfigMinimal(t *testing.T) {
	raw := []byte(`{
		"schema_version":"argus.bot/v1",
		"slug":"security-auditor",
		"name":"Security",
		"role":"security",
		"harness":"claude",
		"gate_mode":"advisory"
	}`)
	cfg, err := ParseConfig(raw)
	if err != nil {
		t.Fatalf("ParseConfig: %v", err)
	}
	if cfg.Slug != "security-auditor" || cfg.Role != RoleSecurity {
		t.Fatalf("unexpected cfg: %+v", cfg)
	}
}

func TestParseConfigRejects(t *testing.T) {
	valid := mustJSON(t, validConfig(t))
	cases := []struct {
		name string
		raw  []byte
		want string
	}{
		{"empty", nil, "配置为空"},
		{"oversize", []byte(strings.Repeat("a", MaxConfigBytes+1)), "字节上限"},
		// append 到 valid[:len-1] 会复用底层数组（cap 足够时）——先复制再截断，
		// 否则后续 trailing 用例读到被改写的 valid。
		{"unknown field", append(append([]byte{}, valid[:len(valid)-1]...), []byte(`,"bogus":1}`)...), "unknown field"},
		{"trailing", append(append([]byte{}, valid...), []byte(`{}`)...), "尾随内容"},
		{"bad schema", mustJSON(t, func() Config { c := validConfig(t); c.SchemaVersion = "v2"; return c }()), "schema_version"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ParseConfig(tc.raw); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("want error containing %q, got %v", tc.want, err)
			}
		})
	}
}

func TestNormalizeDefaults(t *testing.T) {
	var cfg Config
	cfg.Normalize()
	if cfg.ExecutionMode != ExecutionNative {
		t.Fatalf("execution_mode default = %q", cfg.ExecutionMode)
	}
	if cfg.GateMode != GateAdvisory {
		t.Fatalf("gate_mode default = %q", cfg.GateMode)
	}
	if cfg.Execution.TimeoutSeconds != DefaultTimeoutSeconds {
		t.Fatalf("timeout default = %d", cfg.Execution.TimeoutSeconds)
	}
	if cfg.Execution.Sandbox != SandboxReadonly {
		t.Fatalf("sandbox default = %q", cfg.Execution.Sandbox)
	}
	if cfg.Execution.MaxReviewN != 1 {
		t.Fatalf("max_review_n default = %d", cfg.Execution.MaxReviewN)
	}
}

func TestEffectiveFallbacks(t *testing.T) {
	cfg := Config{ExecutionMode: "bogus", GateMode: "bogus", Execution: Execution{TimeoutSeconds: -1, Sandbox: "bogus", MaxReviewN: 99}}
	if got := cfg.EffectiveExecutionMode(); got != ExecutionNative {
		t.Fatalf("execution fallback = %q", got)
	}
	if got := cfg.EffectiveGateMode(); got != GateAdvisory {
		t.Fatalf("gate fallback = %q", got)
	}
	if got := cfg.Execution.EffectiveTimeoutSeconds(); got != DefaultTimeoutSeconds {
		t.Fatalf("timeout fallback = %d", got)
	}
	if got := cfg.Execution.EffectiveSandbox(); got != SandboxReadonly {
		t.Fatalf("sandbox fallback = %q", got)
	}
	if got := cfg.Execution.EffectiveMaxReviewN(); got != 1 {
		t.Fatalf("max_review_n fallback = %d", got)
	}
}
