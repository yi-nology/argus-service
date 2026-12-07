package bot

import (
	"strings"
	"testing"
)

func TestTemplatesValid(t *testing.T) {
	ts := Templates()
	if len(ts) != 12 {
		t.Fatalf("template count = %d, want 12", len(ts))
	}
	seen := map[string]bool{}
	for _, tpl := range ts {
		t.Run(tpl.Key, func(t *testing.T) {
			if tpl.Key == "" || seen[tpl.Key] {
				t.Fatalf("template key empty/duplicate: %q", tpl.Key)
			}
			seen[tpl.Key] = true
			if !IsValidRole(tpl.Role) {
				t.Fatalf("role %q invalid", tpl.Role)
			}
			if !IsValidGateMode(tpl.GateMode) {
				t.Fatalf("gate %q invalid", tpl.GateMode)
			}
			if strings.TrimSpace(tpl.Instructions) == "" {
				t.Fatal("instructions empty")
			}
			if tpl.GateMode == GateBlocking && strings.TrimSpace(tpl.Instructions) == "" {
				t.Fatal("blocking template without instructions")
			}
			cfg, err := tpl.ToConfig("tpl-"+tpl.Key, "codex")
			if err != nil {
				t.Fatalf("ToConfig: %v", err)
			}
			if cfg.SchemaVersion != SchemaV1 || cfg.Harness != "codex" {
				t.Fatalf("unexpected cfg: %+v", cfg)
			}
			if cfg.EffectiveExecutionMode() != ExecutionNative {
				t.Fatalf("template should default native, got %q", cfg.EffectiveExecutionMode())
			}
		})
	}
}

func TestFindTemplate(t *testing.T) {
	if _, ok := FindTemplate("security-auditor"); !ok {
		t.Fatal("security-auditor template missing")
	}
	if _, ok := FindTemplate(" no-such "); ok {
		t.Fatal("unknown template should not be found")
	}
}

func TestTemplatesReturnsCopy(t *testing.T) {
	a := Templates()
	a[0].Name = "mutated"
	b := Templates()
	if b[0].Name == "mutated" {
		t.Fatal("Templates must return a copy")
	}
}

func TestTemplateToConfigRejectsBadHarness(t *testing.T) {
	tpl, ok := FindTemplate("go-expert")
	if !ok {
		t.Fatal("go-expert template missing")
	}
	if _, err := tpl.ToConfig("go-expert", ""); err == nil {
		t.Fatal("empty harness should be rejected")
	}
}
