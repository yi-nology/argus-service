// service_hand_routes_test.go —— 手挂路由授权门防漂移：
//  1. 注册对账：Register*Routes 实际挂载面与 HandRouteList 逐条一致
//     （漏登记 / 登记了没挂 / 路径打错字都在这里红）。
//  2. 匿名探针：受保护手挂面无 Bearer 必须 401（公开面跳过——设计背书）。
package service

import (
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/common/ut"

	"github.com/yi-nology/argus/internal/config"
	"github.com/yi-nology/argus/internal/storage"
)

// newHandRouteSvc 最小装配（挂路由只要 BearerMiddleware 可用）。
func newHandRouteSvc(t *testing.T) *Service {
	t.Helper()
	st, err := storage.Open(filepath.Join(t.TempDir(), "hand-routes.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return &Service{
		Store: st,
		Cfg: &config.Config{
			APIToken: "test-admin-token",
			Platforms: map[string]config.PlatformConfig{
				"gitea": {Token: "t"},
			},
		},
		Log: testLogger{},
	}
}

// registerServiceHandRoutes 按 main.go registerCustom 的同序挂全部 service 手挂面。
// webhookout.RegisterRoutes 在 webhookout 包内对账（它 import service，反向会成环）。
func registerServiceHandRoutes(t *testing.T, h *server.Hertz, s *Service) {
	t.Helper()
	RegisterLearningsRoutes(h, s)
	RegisterWebhookInboundRoutes(h, s)
	RegisterFindingsAttributionRoutes(h, s)
	RegisterFeedbackRoutes(h, s)
	RegisterTelemetryRoutes(h, s)
	RegisterPlatformsRoutes(h, s)
	RegisterAuthManageRoutes(h, s)
	RegisterAuditRoutes(h, s)
	RegisterSSORoutes(h, s)
	RegisterConsoleScaleRoutes(h, s)
	RegisterSystemRoutes(h, s)
}

// expectedServiceHandPaths HandRouteList 中归属 service 包注册的行
// （剔除 webhookout.RegisterRoutes 的 7 条出站订阅面）。
func expectedServiceHandPaths() map[string]bool {
	out := map[string]bool{}
	for _, r := range HandRouteList() {
		p := r.Path
		if strings.HasPrefix(p, "/controlplane/webhook/subscriptions") ||
			strings.HasPrefix(p, "/controlplane/webhook/deliveries") {
			continue // webhookout 包内对账
		}
		out[r.Method+" "+p] = true
	}
	return out
}

// TestHandRoutesRegisteredExactly 注册对账：引擎实际路由 == HandRouteList 声明。
func TestHandRoutesRegisteredExactly(t *testing.T) {
	h := server.New(server.WithHostPorts("127.0.0.1:0"))
	svc := newHandRouteSvc(t)
	registerServiceHandRoutes(t, h, svc)

	want := expectedServiceHandPaths()
	got := map[string]bool{}
	for _, ri := range h.Engine.Routes() {
		// 手挂面之外的路由（本测试引擎只挂手挂面）——理论为空，防御性跳过框架路由。
		key := ri.Method + " " + ri.Path
		got[key] = true
	}

	for key := range want {
		if !got[key] {
			t.Errorf("HandRouteList 声明但未注册: %s（登记了没挂 / 路径打错字）", key)
		}
	}
	for key := range got {
		if !want[key] {
			t.Errorf("已注册但 HandRouteList 未登记: %s（新挂路由漏登记，授权门/探针盲区）", key)
		}
	}
}

// TestHandRoutesAnonymousProbe 受保护手挂面匿名 401；公开面不探（设计背书）。
func TestHandRoutesAnonymousProbe(t *testing.T) {
	h := server.New(server.WithHostPorts("127.0.0.1:0"))
	svc := newHandRouteSvc(t)
	registerServiceHandRoutes(t, h, svc)

	public := HandPublicPaths()
	svcOwned := expectedServiceHandPaths()
	for _, key := range HandProtectedPaths() {
		if public[key] || !svcOwned[key] {
			continue // webhookout 出站面在 webhookout 包内探针（此处未挂载，404 非鉴权信号）
		}
		method, path, _ := strings.Cut(key, " ")
		// 参数段替换为探针值（与 e2e TestAuthzProbe 同纪律）。
		path = strings.ReplaceAll(path, ":fp", "abcdef0123456789")
		path = strings.ReplaceAll(path, ":key", "k1")
		path = strings.ReplaceAll(path, ":id", "1")
		path = strings.ReplaceAll(path, ":tenant", "default")
		path = strings.ReplaceAll(path, ":platform", "gitea")
		path = strings.ReplaceAll(path, ":username", "alice")
		r := ut.PerformRequest(h.Engine, method, path, nil)
		if r.Code != http.StatusUnauthorized {
			t.Errorf("🔒 手挂路由匿名可访问: %s → %d（期望 401，Bearer 中间件疑似漏挂）", key, r.Code)
		}
	}
}

// TestHandRoutesPublicPathsReachable 公开面匿名不得 401（挂了鉴权=协议端点断链）。
func TestHandRoutesPublicPathsReachable(t *testing.T) {
	h := server.New(server.WithHostPorts("127.0.0.1:0"))
	svc := newHandRouteSvc(t)
	registerServiceHandRoutes(t, h, svc)

	for key := range HandPublicPaths() {
		method, path, _ := strings.Cut(key, " ")
		r := ut.PerformRequest(h.Engine, method, path, nil,
			ut.Header{Key: "Content-Type", Value: "application/json"})
		if r.Code == http.StatusUnauthorized {
			t.Errorf("公开手挂面被鉴权拦死: %s（SSO/遥测协议端点断链）", key)
		}
	}
}
