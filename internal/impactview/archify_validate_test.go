// archify_validate_test.go —— 用真实 archify 校验 BuildArchifyIR 产出的
// Architecture IR（可选门禁：本机未装 archify 时 Skip，CI 仍跑全部结构单测）。

package impactview

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yi-nology/argus/internal/domain"
	"github.com/yi-nology/argus/internal/storage"
)

func archifyValidateCommand(t *testing.T) []string {
	t.Helper()
	if v := strings.TrimSpace(os.Getenv("ARGUS_ARCHIFY_BIN")); v != "" {
		if strings.HasSuffix(v, ".mjs") {
			return []string{"node", v}
		}
		return []string{v}
	}
	if home := strings.TrimSpace(os.Getenv("ARGUS_ARCHIFY_HOME")); home != "" {
		p := filepath.Join(home, "archify", "bin", "archify.mjs")
		if _, err := os.Stat(p); err == nil {
			return []string{"node", p}
		}
	}
	if p, err := exec.LookPath("archify"); err == nil {
		return []string{p}
	}
	t.Skip("未找到 archify（设置 ARGUS_ARCHIFY_BIN / ARGUS_ARCHIFY_HOME 或 PATH），跳过 IR 校验")
	return nil
}

func TestArchifyIRValidatesWithArchify(t *testing.T) {
	base := archifyValidateCommand(t)
	optsWithView := ViewOpts{
		Compare: &ImpactCompare{
			PrevTaskID:   "task-prev",
			RiskBefore:   Risk{Level: RiskMedium, Score: 60},
			RiskAfter:    Risk{Level: RiskHigh, Score: 78},
			AddedNodes:   []Node{{ID: "test:internal/b/b_test.go", Kind: KindTest, Label: "b_test.go"}},
			RemovedNodes: []Node{{ID: "pkg:internal/old", Kind: KindPackage, Label: "internal/old"}},
			AddedEdges:   []Edge{{From: "file:internal/a/a.go", To: "pkg:internal/b", Rel: RelImport}},
			RemovedEdges: []Edge{{From: "file:internal/a/a.go", To: "pkg:internal/old", Rel: RelImport}},
		},
		Findings: []domain.Finding{
			{File: "internal/a/a.go", Line: 12, Severity: "high", Comment: "空指针风险"},
			{File: "other.go", Line: 1, Severity: "low", Comment: "孤立意见"},
		},
		History: map[string]storage.FindingFileHistory{
			"internal/a/a.go": {Total: 5, Suppressed: 1},
		},
	}
	cases := []struct {
		name string
		opts ViewOpts
	}{
		{"basic", ViewOpts{}},
		{"viewopts", optsWithView},
		{"repomode", ViewOpts{RepoMode: true}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := MarshalArchifyIR(archifyFixture(), tc.opts)
			if err != nil {
				t.Fatalf("MarshalArchifyIR: %v", err)
			}
			irPath := filepath.Join(t.TempDir(), tc.name+".architecture.json")
			if err := os.WriteFile(irPath, raw, 0o600); err != nil {
				t.Fatal(err)
			}
			args := append(append([]string{}, base[1:]...),
				"validate", "architecture", irPath, "--quality", "standard", "--json")
			out, err := exec.Command(base[0], args...).CombinedOutput()
			if err != nil {
				t.Fatalf("archify validate 失败: %v\n%s", err, out)
			}
			var res struct {
				OK bool `json:"ok"`
			}
			if err := json.Unmarshal(out, &res); err != nil {
				t.Fatalf("validate 输出不是 JSON: %v\n%s", err, out)
			}
			if !res.OK {
				t.Fatalf("archify validate ok=false:\n%s", out)
			}
		})
	}
}
