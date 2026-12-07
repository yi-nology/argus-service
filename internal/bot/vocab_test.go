package bot

import "testing"

func TestVocabKeys(t *testing.T) {
	groups := []struct {
		name string
		keys []string
		ok   func(string) bool
	}{
		{"status", StatusKeys(), IsValidStatus},
		{"execution", ExecutionModeKeys(), IsValidExecutionMode},
		{"gate", GateModeKeys(), IsValidGateMode},
		{"sandbox", SandboxKeys(), IsValidSandbox},
		{"role", RoleKeys(), IsValidRole},
		{"event", EventKeys(), IsValidEvent},
	}
	for _, g := range groups {
		t.Run(g.name, func(t *testing.T) {
			if len(g.keys) == 0 {
				t.Fatal("empty vocabulary")
			}
			seen := map[string]bool{}
			for _, k := range g.keys {
				if k == "" {
					t.Fatal("empty key")
				}
				if seen[k] {
					t.Fatalf("duplicate key %q", k)
				}
				seen[k] = true
				if !g.ok(k) {
					t.Fatalf("key %q not accepted by validator", k)
				}
			}
			if g.ok("__bogus__") {
				t.Fatal("bogus key accepted")
			}
		})
	}
}

func TestEventKeys(t *testing.T) {
	want := []string{"cr.opened", "cr.synchronize", "cr.synchronized", "cr.reopened"}
	got := EventKeys()
	if len(got) != len(want) {
		t.Fatalf("event keys = %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("event[%d] = %q, want %q", i, got[i], want[i])
		}
	}
}
