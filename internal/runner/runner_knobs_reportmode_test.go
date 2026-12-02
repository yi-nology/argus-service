// runner_knobs_reportmode_test.go —— loadTaskKnobs 读 report_mode 的读取层复现
// （#137 v9.5.0 运行时简报未产出——43 实测疑点收窄到 knobs 值，本测试钉读取层）。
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

func TestLoadTaskKnobsReadsReportMode(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "knobs.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	mode := "both"
	if err := st.UpsertRepoSetting(context.Background(), &storage.RepoSetting{
		TenantID: "default", Platform: "gitlab", Owner: "obs", Repo: "ops/customer-upgrade",
		SettingsJSON: string(mustJSON(&reposettings.Settings{ReportMode: &mode})),
	}); err != nil {
		t.Fatal(err)
	}
	r := &Runner{Store: st, Cfg: &config.Config{}, Log: logx.Nop()}
	task := storage.NewTask("code_review", "gitlab", "obs", "ops/customer-upgrade", "2")
	k := r.loadTaskKnobs(context.Background(), task)
	if k.reportMode != "both" {
		t.Fatalf("loadTaskKnobs 读 report_mode=%q, want both——读取层复现简报静默", k.reportMode)
	}
}

func mustJSON(s *reposettings.Settings) []byte {
	b, err := s.Normalize()
	if err != nil {
		panic(err)
	}
	return b
}
