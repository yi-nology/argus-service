package doctor

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/yi-nology/argus/internal/config"
)

func TestDiagnoseHealthyAndJSONCLI(t *testing.T) {
	tmp := t.TempDir()
	dbPath := filepath.Join(tmp, "doctor.db")
	workDir := filepath.Join(tmp, "work")

	t.Setenv("ARGUS_SECRETS_MASTER_KEY", "doctor-test-master-key")
	t.Setenv("ARGUS_OUTBOUND_MODE", "enforce")
	t.Setenv("ARGUS_APITOKEN", "doctor-token")
	t.Setenv("ARGUS_DB_DSN", dbPath)
	t.Setenv("ARGUS_WORK_ROOT", workDir)

	cfg := &config.Config{
		Addr:               ":8899",
		MaxConcurrentTasks: 2,
		APIToken:           "doctor-token",
		CORSAllowOrigins:   []string{"https://argus.corp.local"},
		DBDSN:              dbPath,
		WorkRoot:           workDir,
	}
	rep := Diagnose(context.Background(), cfg, true)
	if rep.Failed != 0 {
		t.Fatalf("健康环境不应有 FAIL: %+v", rep.Items)
	}
	if rep.Passed < 5 {
		t.Fatalf("期望至少 5 项 PASS，got %+v", rep)
	}

	var out, errBuf bytes.Buffer
	code := runWith([]string{"--json"}, &out, &errBuf)
	if code != 0 {
		t.Fatalf("doctor --json 退出码=%d stderr=%s stdout=%s", code, errBuf.String(), out.String())
	}
	var parsed Report
	if err := json.Unmarshal(out.Bytes(), &parsed); err != nil || len(parsed.Items) == 0 {
		t.Fatalf("JSON 解析失败: err=%v out=%s", err, out.String())
	}
}

func TestDiagnoseWarnsWhenMasterKeyUnset(t *testing.T) {
	t.Setenv("ARGUS_SECRETS_MASTER_KEY", "")
	t.Setenv("ARGUS_OUTBOUND_MODE", "warn")
	cfg := &config.Config{
		Addr:     ":8899",
		WorkRoot: t.TempDir(),
	}
	rep := Diagnose(context.Background(), cfg, false)
	if rep.Warned < 2 {
		t.Fatalf("未配主密钥且 SSRF=warn 时应产生至少 2 项 WARN，got %+v", rep.Items)
	}
}
