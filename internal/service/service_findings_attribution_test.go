// service_findings_attribution_test.go —— G3 人工归因入口：短码解析 →
// resolution 落库 + 授权纪律（admin/仓库）+ 手挂路由端到端。
package service

import (
	"context"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/common/ut"

	"github.com/yi-nology/argus/internal/config"
	"github.com/yi-nology/argus/internal/domain"
	"github.com/yi-nology/argus/internal/storage"
)

func newAttributionSvc(t *testing.T) *Service {
	t.Helper()
	st, err := storage.Open(filepath.Join(t.TempDir(), "attribution.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return &Service{
		Store: st,
		Cfg: &config.Config{Platforms: map[string]config.PlatformConfig{
			"gitea": {Token: "t"},
		}},
		Log: testLogger{},
	}
}

// seedAttributionPrint 落一条可归因的意见（短码 = print 前缀）。
func seedAttributionPrint(t *testing.T, svc *Service, ctx context.Context, fp string) {
	t.Helper()
	f := domain.Finding{File: "a.go", Line: 3, Severity: "high", Comment: "x", By: "correctness"}
	if _, err := svc.Store.UpsertPrint(ctx, "gitea", "acme", "app", "7", fp, f, "t1", time.Now()); err != nil {
		t.Fatal(err)
	}
}

func TestMarkFindingIgnored(t *testing.T) {
	svc := newAttributionSvc(t)
	ctx := ContextWithScope(context.Background(), "admin")
	seedAttributionPrint(t, svc, ctx, "abc0aaaaaaaaaaa")

	got, err := svc.MarkFindingIgnored(ctx, "gitea", "acme", "app", "7", "abc0aaaaaaaaaaa")
	if err != nil {
		t.Fatalf("MarkFindingIgnored: %v", err)
	}
	if got["matched"] != true || got["resolution"] != "ignored" {
		t.Fatalf("响应不符: %+v", got)
	}
	rows, err := svc.Store.ListFindingPrints(ctx, "gitea", "acme", "app", "7")
	if err != nil || len(rows) != 1 {
		t.Fatalf("ListFindingPrints: %v rows=%d", err, len(rows))
	}
	if rows[0].Resolution != storage.ResolutionIgnored {
		t.Fatalf("resolution=%q, want ignored", rows[0].Resolution)
	}
}

func TestMarkFindingAddressed(t *testing.T) {
	svc := newAttributionSvc(t)
	ctx := ContextWithScope(context.Background(), "admin")
	seedAttributionPrint(t, svc, ctx, "abc0bbbbbbbbbbb")

	got, err := svc.MarkFindingAddressed(ctx, "gitea", "acme", "app", "7", "abc0bbbbbbbbbbb")
	if err != nil {
		t.Fatalf("MarkFindingAddressed: %v", err)
	}
	if got["resolution"] != "addressed" {
		t.Fatalf("响应不符: %+v", got)
	}
	rows, _ := svc.Store.ListFindingPrints(ctx, "gitea", "acme", "app", "7")
	if rows[0].Resolution != storage.ResolutionAddressed {
		t.Fatalf("resolution=%q, want addressed", rows[0].Resolution)
	}
}

func TestMarkFindingAuthzAndValidation(t *testing.T) {
	svc := newAttributionSvc(t)
	admin := ContextWithScope(context.Background(), "admin")
	seedAttributionPrint(t, svc, admin, "abc0ccccccccccc")

	// 非 admin scope 拒绝（信任边界写操作）。
	if _, err := svc.MarkFindingIgnored(ContextWithScope(context.Background(), "ci"), "gitea", "acme", "app", "7", "abc0ccccccccccc"); err == nil {
		t.Fatal("非 admin 应拒绝")
	}
	// 短码未匹配 → 明确报错（不是静默成功）。
	if _, err := svc.MarkFindingIgnored(admin, "gitea", "acme", "app", "7", "deadbeefdead00"); err == nil {
		t.Fatal("未匹配短码应报错")
	}
	// 入参形态：fp 过短拒绝。
	if _, err := svc.MarkFindingIgnored(admin, "gitea", "acme", "app", "7", "ab"); err == nil {
		t.Fatal("过短 fp 应拒绝")
	}
	// number 非数字拒绝。
	if _, err := svc.MarkFindingIgnored(admin, "gitea", "acme", "app", "x7", "abc0ccccccccccc"); err == nil {
		t.Fatal("非数字 number 应拒绝")
	}
}

// TestAttributionRoutes 手挂路由端到端：真 Register + Bearer（admin token
// 经中间件注入 scope）+ 归因写库。路由缺失 → 404；短码未匹配 → 400。
func TestAttributionRoutes(t *testing.T) {
	svc := newAttributionSvc(t)
	admin := ContextWithScope(context.Background(), "admin")
	seedAttributionPrint(t, svc, admin, "abc0ddddddddddd")
	seedAttributionPrint(t, svc, admin, "abc0eeeeeeeeeee")

	svc.Cfg.APIToken = "route-token"
	h := server.New(server.WithHostPorts("127.0.0.1:0"))
	// 真中间件 + 真路由注册（scope 经 Bearer 注入）。
	RegisterFindingsAttributionRoutes(h, svc)

	// 正常归因：200。
	resp := ut.PerformRequest(h.Engine, http.MethodPost, "/findings/abc0ddddddddddd/ignore",
		&ut.Body{Body: strings.NewReader(`{"platform":"gitea","owner":"acme","repo":"app","number":"7"}`), Len: 62},
		ut.Header{Key: "Content-Type", Value: "application/json"},
		ut.Header{Key: "Authorization", Value: "Bearer route-token"})
	if resp.Code != http.StatusOK {
		t.Fatalf("归因应 200, got %d: %s", resp.Code, resp.Body.String())
	}
	rows, _ := svc.Store.ListFindingPrints(admin, "gitea", "acme", "app", "7")
	if rows[0].Resolution != storage.ResolutionIgnored {
		t.Fatalf("resolution=%q, want ignored", rows[0].Resolution)
	}

	// 无 Bearer → 401（中间件 fail-closed）。
	respNoAuth := ut.PerformRequest(h.Engine, http.MethodPost, "/findings/abc0eeeeeeeeeee/addressed",
		&ut.Body{Body: strings.NewReader(`{"platform":"gitea","owner":"acme","repo":"app","number":"7"}`), Len: 62},
		ut.Header{Key: "Content-Type", Value: "application/json"})
	if respNoAuth.Code != http.StatusUnauthorized {
		t.Fatalf("无 Bearer 应 401, got %d", respNoAuth.Code)
	}
}
