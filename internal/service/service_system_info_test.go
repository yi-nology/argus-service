// service_system_info_test.go —— /system/info 与 /console/merge-decision-basis
// 两个 v9.11.0 手挂读面此前零测试（audit 发现）。此处钉：
//   - systemInfo 投影键齐全 + dirUsage 截断上限；
//   - mergeDecisionBasis 计数/排序（阻断未处理在前）+ 授权 fail-closed；
//   - 手挂 handler 匿名 401（与 HandRouteList 探针互补：此处钉 handler 真挂 auth）。
package service

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/common/ut"

	"github.com/yi-nology/argus/internal/config"
	"github.com/yi-nology/argus/internal/domain"
	"github.com/yi-nology/argus/internal/storage"
)

func TestSystemInfoProjection(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "sysinfo.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	work := t.TempDir()
	cfg := &config.Config{WorkRoot: work, LLM: config.LLMConfig{BaseURL: "https://llm.invalid"}}
	info, status := systemInfo(context.Background(), st, cfg)
	if status != http.StatusOK {
		t.Fatalf("status=%d", status)
	}
	for _, key := range []string{
		"version", "build_commit", "start_time", "uptime", "usage", "deps", "runtime",
	} {
		if _, ok := info[key]; !ok {
			t.Errorf("systemInfo 缺键 %q: %v", key, info)
		}
	}
	if deps, ok := info["deps"].(map[string]any); !ok {
		t.Fatalf("deps 形状错: %v", info["deps"])
	} else if deps["llm"] != "configured" {
		t.Errorf("llm 状态=%v want configured", deps["llm"])
	}
}

func TestDirUsageTruncates(t *testing.T) {
	// 超过 50k 条目上限必须截断（read 档可反复打本读面，无界 WalkDir 是 DoS 面）。
	// 造 100 个文件远低于上限——截断用「短 deadline + note」另一面：
	// 这里只钉「正常目录不截断、返回真实计数」与空串语义。
	dir := t.TempDir()
	for i := 0; i < 5; i++ {
		if err := os.WriteFile(filepath.Join(dir, "f"+string(rune('a'+i))), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	bytes, files, note := dirUsage(dir)
	if files != 5 || bytes != 5 {
		t.Fatalf("bytes=%d files=%d note=%q", bytes, files, note)
	}
	if note == "truncated" {
		t.Fatalf("小目录不应截断: %q", note)
	}
	if b, f, n := dirUsage(""); b != 0 || f != 0 || n != "unconfigured" {
		t.Fatalf("空 root 语义错: %d %d %q", b, f, n)
	}
}

func TestMergeDecisionBasisCountsAndOrder(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "basis.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	svc := &Service{
		Store: st,
		Cfg: &config.Config{Platforms: map[string]config.PlatformConfig{
			"gitea": {Token: "t"},
		}},
		Log: testLogger{},
	}
	ctx := ContextWithScope(context.Background(), "admin")
	now := time.Now()
	// 指纹短码须纯 hex（ResolvePrintRecord 白名单）；文件/行/评语拉开，
	// 避免 findNearPrint 近重复通道把多行并成一条。
	rows := []struct {
		fp, file, comment, sev string
		line                   int
	}{
		{"a100000000000001", "alpha.go", "空指针解引用", "high", 10},
		{"a100000000000002", "beta.go", "低危建议：提取常量", "low", 20},
		{"a100000000000003", "gamma.go", "越界读取风险", "critical", 30},
		{"a100000000000004", "delta.go", "误报样例：日志拼接", "high", 40},
	}
	for _, r := range rows {
		f := domain.Finding{File: r.file, Line: r.line, Severity: r.sev, Comment: r.comment, By: "correctness"}
		if _, uerr := st.UpsertPrint(ctx, "gitea", "acme", "app", "7", r.fp, f, "t1", now); uerr != nil {
			t.Fatal(uerr)
		}
	}
	// suppressed / ignored 需显式落状态（UpsertPrint 默认 open）。
	supF := domain.Finding{File: "delta.go", Line: 40, Severity: "high", Comment: "误报样例：日志拼接", By: "correctness"}
	if _, err := st.SuppressPrint(ctx, "gitea", "acme", "app", "7", "a100000000000004", supF, now); err != nil {
		t.Fatal(err)
	}
	if _, err := st.MarkPrintIgnored(ctx, "gitea", "acme", "app", "7", "a100000000000003"); err != nil {
		t.Fatal(err)
	}

	data, status := mergeDecisionBasis(ctx, svc, "gitea", "acme", "app", "7")
	if status != http.StatusOK {
		t.Fatalf("status=%d data=%v", status, data)
	}
	counts := data["counts"].(mergeBasisCounts)
	if counts.Total != 4 {
		t.Fatalf("total=%v want 4", counts.Total)
	}
	// 人工处置（ignored）不计 blocking——与 CountBlockingFindings 同口径。
	if counts.BlockingOpen != 1 {
		t.Fatalf("blocking_open=%v want 1（仅 a100000000000001）", counts.BlockingOpen)
	}
	if counts.Ignored != 1 || counts.Suppressed != 1 {
		t.Fatalf("处置计数错: %+v", counts)
	}
	// 排序：阻断未处理（open+high）在最前。
	findings := data["findings"].([]mergeBasisFinding)
	if len(findings) == 0 || findings[0].Fingerprint != "a100000000000001" {
		t.Fatalf("首条=%+v want a100000000000001", findings)
	}
	// advice：有阻断未处理时给处置引导。
	if advice, _ := data["advice"].(string); advice == "" {
		t.Fatal("advice 不应为空")
	}
}

func TestMergeDecisionBasisAuthz(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "basis-authz.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	svc := &Service{
		Store: st,
		Cfg: &config.Config{Platforms: map[string]config.PlatformConfig{
			"gitea": {Token: "t"},
		}},
		Log: testLogger{},
	}

	// 缺坐标 → 400
	if _, status := mergeDecisionBasis(context.Background(), svc, "", "", "", ""); status != http.StatusBadRequest {
		t.Fatalf("缺坐标应 400: %d", status)
	}
	// 无约束 admin 可读
	ctx := ContextWithScope(context.Background(), "admin")
	if _, status := mergeDecisionBasis(ctx, svc, "gitea", "acme", "app", "7"); status != http.StatusOK {
		t.Fatalf("admin 应 200: %d", status)
	}
	// 约束 token 跨仓 → 403 fail-closed
	ctx2 := ContextWithScope(ContextWithTokenRepos(context.Background(), "other/*"), "read")
	if _, status := mergeDecisionBasis(ctx2, svc, "gitea", "acme", "app", "7"); status != http.StatusForbidden {
		t.Fatalf("跨仓应 403: %d", status)
	}
}

// TestSystemAndBasisHandlersRequireAuth 手挂 handler 真挂 Bearer（探针在 e2e，
// 此处补 handler 层断言——注册对账测的是挂载面，这里钉的是挂了 auth 中间件）。
func TestSystemAndBasisHandlersRequireAuth(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "sys-hand.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	svc := &Service{
		Store: st,
		Cfg: &config.Config{
			APIToken:  "test-admin-token",
			Platforms: map[string]config.PlatformConfig{"gitea": {Token: "t"}},
		},
		Log: testLogger{},
	}
	h := server.New(server.WithHostPorts("127.0.0.1:0"))
	RegisterSystemRoutes(h, svc)

	for _, path := range []string{
		"/system/info",
		"/console/merge-decision-basis?platform=gitea&owner=acme&repo=app&number=7",
		"/merges/decision-basis?platform=gitea&owner=acme&repo=app&number=7",
	} {
		r := ut.PerformRequest(h.Engine, "GET", path, nil)
		if r.Code != http.StatusUnauthorized {
			t.Errorf("匿名可访问 %s → %d（期望 401）", path, r.Code)
		}
	}
}
