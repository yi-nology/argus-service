package runner

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/oekit/logx"

	"github.com/yi-nology/argus/internal/config"
	"github.com/yi-nology/argus/internal/reposettings"
	"github.com/yi-nology/argus/internal/storage"
)

func TestLoadTaskKnobsReadsDecisionCIPolicy(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "knobs-ci.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	policy := reposettings.DecisionCIPolicyDegrade
	if err := st.UpsertRepoSetting(context.Background(), &storage.RepoSetting{
		TenantID: "default", Platform: "gitlab", Owner: "obs", Repo: "ops/chart",
		SettingsJSON: string(mustJSON(&reposettings.Settings{DecisionCIPolicy: &policy})),
	}); err != nil {
		t.Fatal(err)
	}
	r := &Runner{Store: st, Cfg: &config.Config{}, Log: logx.Nop()}
	task := storage.NewTask("requirement_compliance", "gitlab", "obs", "ops/chart", "2")
	k := r.loadTaskKnobs(context.Background(), task)
	if k.decisionCIPolicy != reposettings.DecisionCIPolicyDegrade {
		t.Fatalf("loadTaskKnobs decisionCIPolicy=%q, want degrade", k.decisionCIPolicy)
	}
	// 无仓库覆盖：保持空（消费端落 display 默认，不改变既有行为）。
	plain := storage.NewTask("requirement_compliance", "gitlab", "obs", "ops/other", "1")
	if k := r.loadTaskKnobs(context.Background(), plain); k.decisionCIPolicy != "" {
		t.Fatalf("无覆盖应保持空: %q", k.decisionCIPolicy)
	}
}
