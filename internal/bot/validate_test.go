package bot

import (
	"strings"
	"testing"
)

func TestValidateRejects(t *testing.T) {
	longName := strings.Repeat("名", MaxNameBytes+1)
	longDesc := strings.Repeat("描", MaxDescriptionBytes+1)
	longInstr := strings.Repeat("a", MaxInstructionsBytes+1)

	cases := []struct {
		name   string
		mutate func(*Config)
		want   string
	}{
		{"schema", func(c *Config) { c.SchemaVersion = "" }, "schema_version"},
		{"slug empty", func(c *Config) { c.Slug = "" }, "slug"},
		{"slug upper", func(c *Config) { c.Slug = "Go-Expert" }, "slug"},
		{"slug short", func(c *Config) { c.Slug = "a" }, "slug"},
		{"name empty", func(c *Config) { c.Name = "  " }, "name"},
		{"name long", func(c *Config) { c.Name = longName }, "name"},
		{"description long", func(c *Config) { c.Description = longDesc }, "description"},
		{"role", func(c *Config) { c.Role = "unknown" }, "role"},
		{"harness empty", func(c *Config) { c.Harness = " " }, "harness"},
		{"harness long", func(c *Config) { c.Harness = strings.Repeat("h", MaxHarnessBytes+1) }, "harness"},
		{"execution mode", func(c *Config) { c.ExecutionMode = "parallel" }, "execution_mode"},
		{"gate mode", func(c *Config) { c.GateMode = "advisoryy" }, "gate_mode"},
		{"instructions long", func(c *Config) { c.Instructions = longInstr }, "instructions"},
		{"blocking no instructions", func(c *Config) { c.GateMode = GateBlocking; c.Instructions = "" }, "instructions"},
		{"skill refs empty item", func(c *Config) { c.SkillRefs = []string{"ok", " "} }, "skill_refs"},
		{"skill refs dup", func(c *Config) { c.SkillRefs = []string{"a", "a"} }, "重复"},
		{"skill refs too many", func(c *Config) {
			c.SkillRefs = make([]string, MaxSkillRefs+1)
			for i := range c.SkillRefs {
				c.SkillRefs[i] = "s"
			}
		}, "skill_refs"},
		{"path absolute", func(c *Config) { c.Triggers.Paths = []string{"/etc/passwd"} }, "相对路径"},
		{"path dotdot", func(c *Config) { c.Triggers.Paths = []string{"a/../b"} }, "上级目录"},
		{"path backslash", func(c *Config) { c.Triggers.Paths = []string{`a\b`} }, "反斜杠"},
		{"path empty", func(c *Config) { c.Triggers.Paths = []string{" "} }, "不能为空"},
		{"label empty", func(c *Config) { c.Triggers.Labels = []string{""} }, "不能为空"},
		{"event bad", func(c *Config) { c.Triggers.Events = []string{"push"} }, "events"},
		{"paths too many", func(c *Config) {
			c.Triggers.Paths = make([]string, MaxTriggerPaths+1)
			for i := range c.Triggers.Paths {
				c.Triggers.Paths[i] = "**/*.go"
			}
		}, "paths"},
		{"labels too many", func(c *Config) {
			c.Triggers.Labels = make([]string, MaxTriggerLabels+1)
			for i := range c.Triggers.Labels {
				c.Triggers.Labels[i] = "x"
			}
		}, "labels"},
		{"events too many", func(c *Config) {
			c.Triggers.Events = make([]string, MaxTriggerEvents+1)
			for i := range c.Triggers.Events {
				c.Triggers.Events[i] = EventCROpened
			}
		}, "events"},
		{"timeout low", func(c *Config) { c.Execution.TimeoutSeconds = MinTimeoutSeconds - 1 }, "timeout_seconds"},
		{"timeout high", func(c *Config) { c.Execution.TimeoutSeconds = MaxTimeoutSeconds + 1 }, "timeout_seconds"},
		{"sandbox", func(c *Config) { c.Execution.Sandbox = "container" }, "sandbox"},
		{"review n", func(c *Config) { c.Execution.MaxReviewN = MaxReviewN + 1 }, "max_review_n"},
		{"model slash", func(c *Config) { c.Model = "org/model" }, "model"},
		{"model dotdot", func(c *Config) { c.Model = "a..b" }, "model"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := validConfig(t)
			tc.mutate(&cfg)
			err := cfg.Validate()
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("want error containing %q, got %v", tc.want, err)
			}
		})
	}
}

func TestValidateAcceptsOptionalEmpty(t *testing.T) {
	cfg := Config{
		SchemaVersion: SchemaV1,
		Slug:          "general-reviewer",
		Name:          "General",
		Role:          RoleGeneral,
		Harness:       "builtin",
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("optional-empty config should pass: %v", err)
	}
	if cfg.EffectiveExecutionMode() != ExecutionNative || cfg.EffectiveGateMode() != GateAdvisory {
		t.Fatal("effective defaults mismatch")
	}
}

func TestValidateEventWhitelist(t *testing.T) {
	cfg := validConfig(t)
	cfg.Triggers.Events = []string{EventCROpened, EventCRSynchronized}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("valid events rejected: %v", err)
	}
}

func TestSandboxRank(t *testing.T) {
	if SandboxRank(SandboxReadonly) >= SandboxRank(SandboxWrite) {
		t.Fatal("readonly must be narrower than write")
	}
	if SandboxRank(SandboxWrite) >= SandboxRank(SandboxNetwork) {
		t.Fatal("write must be narrower than network")
	}
	if SandboxRank("bogus") != SandboxRank(SandboxReadonly) {
		t.Fatal("unknown sandbox must fall back to readonly rank")
	}
}
