package reviewflow

import (
	"encoding/json"
	"strings"
	"testing"
)

func baseCfg() Config {
	return Config{
		SchemaVersion: SchemaV1,
		Slug:          "wf-test",
		Name:          "测试工作流",
		Steps: []Step{
			{ID: "base", Bot: "go-expert", Mode: ModeReview},
			{ID: "deep", Bot: "security-reviewer", Mode: ModeReview, Needs: []string{"base"}},
		},
	}
}

func mustValid(t *testing.T, c Config) Config {
	t.Helper()
	c.Normalize()
	if err := c.Validate(); err != nil {
		t.Fatalf("validate: %v", err)
	}
	return c
}

func TestParseConfigStrict(t *testing.T) {
	raw, _ := json.Marshal(baseCfg())
	cfg, err := ParseConfig(raw)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Normalize()
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	if _, err := ParseConfig([]byte(`{"unknown":1}`)); err == nil {
		t.Fatal("unknown field should be rejected")
	}
	if _, err := ParseConfig(append(raw, []byte(` {}`)...)); err == nil {
		t.Fatal("trailing content should be rejected")
	}
	big := baseCfg()
	big.Description = strings.Repeat("x", MaxConfigBytes)
	rawBig, _ := json.Marshal(big)
	if _, err := ParseConfig(rawBig); err == nil {
		t.Fatal("oversize config should be rejected")
	}
}

func TestValidateBasics(t *testing.T) {
	cfg := mustValid(t, baseCfg())
	if cfg.Steps[0].EffectiveMode() != ModeReview {
		t.Fatalf("mode default: %q", cfg.Steps[0].Mode)
	}
	if cfg.Limits.MaxParallel != DefaultMaxParallel {
		t.Fatalf("max_parallel default: %d", cfg.Limits.MaxParallel)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("normalized config should validate: %v", err)
	}
}

func TestValidateRejects(t *testing.T) {
	cases := map[string]func(*Config){
		"bad schema":  func(c *Config) { c.SchemaVersion = "v0" },
		"bad slug":    func(c *Config) { c.Slug = "Bad_Slug" },
		"empty name":  func(c *Config) { c.Name = "  " },
		"empty steps": func(c *Config) { c.Steps = nil },
		"too many steps": func(c *Config) {
			c.Steps = make([]Step, MaxSteps+1)
			for i := range c.Steps {
				c.Steps[i] = Step{ID: "s" + strings.Repeat("x", i), Bot: "b"}
			}
		},
		"bad step id":    func(c *Config) { c.Steps[0].ID = "Bad_ID" },
		"bad bot":        func(c *Config) { c.Steps[0].Bot = "x" },
		"bad mode":       func(c *Config) { c.Steps[0].Mode = "fan" },
		"cross no input": func(c *Config) { c.Steps[1].Mode = ModeCrossReview },
		"review input":   func(c *Config) { c.Steps[0].InputFrom = []string{"base"} },
		"needs missing":  func(c *Config) { c.Steps[1].Needs = []string{"ghost"} },
		"needs self":     func(c *Config) { c.Steps[0].Needs = []string{"base"} },
		"needs dup":      func(c *Config) { c.Steps[1].Needs = []string{"base", "base"} },
		"input not needs": func(c *Config) {
			c.Steps[1].Mode = ModeCrossReview
			c.Steps[1].InputFrom = []string{"base"}
			c.Steps[1].Needs = nil
		},
		"bad parallel":     func(c *Config) { c.Limits.MaxParallel = MaxParallel + 1 },
		"absolute path":    func(c *Config) { c.Steps[0].When.Paths = []string{"/etc/passwd"} },
		"dotdot path":      func(c *Config) { c.Steps[0].When.Paths = []string{"a/../b"} },
		"bad event":        func(c *Config) { c.Steps[0].When.Events = []string{"push"} },
		"bad risk":         func(c *Config) { c.Steps[0].When.MinImpactRisk = "critical" },
		"dup step id":      func(c *Config) { c.Steps[1].ID = "base"; c.Steps[1].Needs = nil },
		"negative version": func(c *Config) { c.Steps[0].BotVersion = -1 },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			cfg := baseCfg()
			mutate(&cfg)
			cfg.Normalize()
			if err := cfg.Validate(); err == nil {
				t.Fatalf("%s should fail validation", name)
			}
		})
	}
}

func TestLayersAndCycle(t *testing.T) {
	cfg := mustValid(t, baseCfg())
	layers, err := cfg.Layers()
	if err != nil {
		t.Fatal(err)
	}
	if len(layers) != 2 || layers[0][0] != "base" || layers[1][0] != "deep" {
		t.Fatalf("layers=%v", layers)
	}
	// 环：base → deep → base
	cfg.Steps[0].Needs = []string{"deep"}
	if _, err := cfg.Layers(); err == nil || !strings.Contains(err.Error(), "环") {
		t.Fatalf("cycle should be detected: %v", err)
	}
	cfg.Steps[0].Needs = nil
}

func TestCrossReviewValid(t *testing.T) {
	cfg := baseCfg()
	cfg.Steps[1].Mode = ModeCrossReview
	cfg.Steps[1].InputFrom = []string{"base"}
	mustValid(t, cfg)
	// input_from 引用不存在
	cfg.Steps[1].InputFrom = []string{"ghost"}
	if err := cfg.Validate(); err == nil {
		t.Fatal("missing input_from should fail")
	}
}

func TestTemplates(t *testing.T) {
	ts := Templates()
	if len(ts) != 3 {
		t.Fatalf("templates=%d", len(ts))
	}
	for _, tp := range ts {
		cfg := tp.Config
		cfg.Normalize()
		if err := cfg.Validate(); err != nil {
			t.Fatalf("template %s invalid: %v", tp.Slug, err)
		}
	}
	// 副本隔离
	ts[0].Config.Steps[0].Bot = "mutated"
	if Templates()[0].Config.Steps[0].Bot == "mutated" {
		t.Fatal("templates should be copied")
	}
}
