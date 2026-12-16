// runner_archanalysis_test.go —— injectArchAnalysis（#229）门控与成功/降级路径。

package runner

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/oagentkit/tools/workcopy"
	"github.com/oekit/logx"

	"github.com/yi-nology/argus/internal/config"
	"github.com/yi-nology/argus/internal/plugin"
)

func writeRunnerArchify(t *testing.T, script string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "archify.sh")
	if err := os.WriteFile(p, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func archifyOKScript() string {
	return `#!/bin/sh
out=""
while [ $# -gt 0 ]; do
  case "$1" in
    --out) out="$2"; shift 2 ;;
    *) shift ;;
  esac
done
mkdir -p "$out"
cat > "$out/findings.json" <<'JSON'
{"diagnostics":[{"code":"coupling/cycle","severity":"warning","message":"cycle in changed file","subject":{"file":"a.ts"}}]}
JSON
echo '{"status":"ok","verdict":"attention","files":3,"counts":{"error":0,"warning":1,"info":0}}'
`
}

func TestInjectArchAnalysisGates(t *testing.T) {
	ptask := &plugin.Task{Artifacts: map[string]string{}}
	pr := gatePR("42", "feature/a")
	diff := &plugin.DiffContext{Files: []plugin.DiffFile{{Path: "a.ts", Included: true}}}
	ctx := context.Background()

	// Cfg 为空 / Archify 未配置 / 无工作副本池：均早退无产物。
	(&Runner{Log: logx.Nop()}).injectArchAnalysis(ctx, pr, diff, ptask)
	(&Runner{Cfg: &config.Config{}, Log: logx.Nop()}).injectArchAnalysis(ctx, pr, diff, ptask)
	(&Runner{Cfg: &config.Config{ArchifyBin: "/bin/true"}, Log: logx.Nop()}).injectArchAnalysis(ctx, pr, diff, ptask)
	(&Runner{Cfg: &config.Config{ArchifyBin: "/bin/true"}, Log: logx.Nop()}).injectArchAnalysis(ctx, pr, diff, nil)
	if len(ptask.Artifacts) != 0 {
		t.Fatalf("门控分支不应有产物: %+v", ptask.Artifacts)
	}
}

func TestInjectArchAnalysisSuccessAndDegrade(t *testing.T) {
	work, bare := initCASFixture(t)
	href := strings.TrimSpace(mustRevParse(t, work, "HEAD"))
	pr := gatePR("42", "feature/a")
	pr.HeadSHA = href
	pr.DefaultBranch = "feature/a"
	// workcopy Ensure 按平台惯例取 refs/pull/<n>/head。
	gitExec(t, bare, "update-ref", "refs/pull/42/head", href)

	pool := workcopy.NewPool(t.TempDir(), logx.Nop())
	pool.CredentialOf = func(string) (string, string, bool) { return "file://" + bare, "x", true }
	st := gateStore(t)
	r := &Runner{Cfg: &config.Config{ArchifyBin: writeRunnerArchify(t, archifyOKScript()), ArchifyTimeout: 10 * 1000 * 1000 * 1000}, WC: pool, Store: st, Log: logx.Nop()}
	ptask := &plugin.Task{ID: "t-arch", Artifacts: map[string]string{}}
	diff := &plugin.DiffContext{Files: []plugin.DiffFile{{Path: "a.ts", Included: true}}}

	r.injectArchAnalysis(context.Background(), pr, diff, ptask)
	sec := ptask.Artifacts[plugin.ArtifactArchAnalysis]
	if !strings.Contains(sec, "===【数据区：") || !strings.Contains(sec, "cycle in changed file") || !strings.Contains(sec, "语言=ts") {
		t.Fatalf("成功路径应注入 DataFence 事实段: %q", sec)
	}

	// 非零退出码：告警降级，不覆盖旧产物、不 panic。
	r.Cfg.ArchifyBin = writeRunnerArchify(t, "#!/bin/sh\nexit 2\n")
	ptask2 := &plugin.Task{ID: "t-arch2", Artifacts: map[string]string{"keep": "v"}}
	r.injectArchAnalysis(context.Background(), pr, diff, ptask2)
	if _, ok := ptask2.Artifacts[plugin.ArtifactArchAnalysis]; ok || ptask2.Artifacts["keep"] != "v" {
		t.Fatalf("失败应降级且不动既有 artifacts: %+v", ptask2.Artifacts)
	}
}
