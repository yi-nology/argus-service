// routes_test.go —— G4 管理面路由行为：投影、请求体契约、授权门、处理器真打。

package webhookout

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/common/ut"

	"github.com/yi-nology/argus/internal/config"
	"github.com/yi-nology/argus/internal/service"
	"github.com/yi-nology/argus/internal/storage"
)

// TestToSubView 投影纯函数：时间格式化 + 字段映射。
func TestToSubView(t *testing.T) {
	at := time.Date(2026, 11, 28, 10, 30, 0, 0, time.UTC)
	v := toSubView(storage.WebhookSubscription{
		ID: "s1", Name: "ci", URL: "https://example.invalid/hook",
		EventTypes: "task.done,*", Status: "active", CreatedBy: "admin", CreatedAt: at,
	})
	if v.ID != "s1" || v.URL != "https://example.invalid/hook" || v.EventTypes != "task.done,*" {
		t.Fatalf("投影字段错: %+v", v)
	}
	if v.Status != "active" || v.CreatedBy != "admin" {
		t.Fatalf("状态/创建者错: %+v", v)
	}
	if v.CreatedAt == "" {
		t.Fatal("CreatedAt 应格式化为非空字符串")
	}
}

// TestCreateSubRequestShape 请求体解码契约（事件类型数组）。
func TestCreateSubRequestShape(t *testing.T) {
	req := createSubReq{Name: "n", URL: "https://x.invalid/h", Secret: "s", EventTypes: []string{"a", "b"}}
	if len(req.EventTypes) != 2 || req.EventTypes[0] != "a" {
		t.Fatalf("请求体形状错: %+v", req)
	}
	if len(createSubReq{}.EventTypes) != 0 {
		t.Fatal("空事件类型应为空数组")
	}
}

// TestRoutesGateDenied 授权门：无 admin 档拒绝，admin 档 + 无会话（静态超管）放行。
func TestRoutesGateDenied(t *testing.T) {
	if service.WebhookManageGate(context.Background()) {
		t.Fatal("无 admin scope 应拒绝")
	}
	ctx := service.ContextWithScope(context.Background(), "admin")
	if !service.WebhookManageGate(ctx) {
		t.Fatal("admin scope 无会话应放行（静态超管）")
	}
}

// TestRoutesHandlers 管理面处理器真打（hertz ut + scope 注入中间件）：
// 列表/创建/再列表 + 无 admin 拒绝，覆盖授权门、解码、投影与落库全链。
func TestRoutesHandlers(t *testing.T) {
	store := openBusStore(t)
	// 静态 admin token（BearerMiddleware fail-closed：无 token = 503，故必配）。
	svc := &service.Service{
		Cfg:   &config.Config{APIToken: "test-admin-token"},
		Log:   testBusLogger(),
		Store: store,
	}
	h := server.New(server.WithHostPorts("127.0.0.1:0"))
	RegisterRoutes(h, svc)
	auth := ut.Header{Key: "Authorization", Value: "Bearer test-admin-token"}

	r := ut.PerformRequest(h.Engine, "GET", "/controlplane/webhook/subscriptions", nil, auth)
	if r.Code != http.StatusOK {
		t.Fatalf("列表应 200，got %d body=%s", r.Code, r.Body.String())
	}

	payload := []byte(`{"name":"ci","url":"https://example.invalid/hook","secret":"s","event_types":["task.done"]}`)
	r2 := ut.PerformRequest(h.Engine, "POST", "/controlplane/webhook/subscriptions",
		&ut.Body{Body: bytes.NewReader(payload), Len: len(payload)},
		ut.Header{Key: "Content-Type", Value: "application/json"}, auth)
	if r2.Code != http.StatusOK && r2.Code != http.StatusCreated {
		t.Fatalf("创建应 2xx，got %d body=%s", r2.Code, r2.Body.String())
	}

	r3 := ut.PerformRequest(h.Engine, "GET", "/controlplane/webhook/subscriptions", nil, auth)
	if r3.Code != http.StatusOK {
		t.Fatalf("列表应 200，got %d", r3.Code)
	}
	if !strings.Contains(r3.Body.String(), "example.invalid/hook") {
		t.Fatalf("列表应含新订阅，body=%s", r3.Body.String())
	}

	// 启停 + 再查（覆盖 setSubStatus 与状态投影）
	sid := extractSubID(t, r3.Body.String())
	r5 := ut.PerformRequest(h.Engine, "POST", "/controlplane/webhook/subscriptions/"+sid+"/disable", nil, auth)
	if r5.Code != http.StatusOK {
		t.Fatalf("禁用应 200，got %d body=%s", r5.Code, r5.Body.String())
	}
	r6 := ut.PerformRequest(h.Engine, "GET", "/controlplane/webhook/subscriptions", nil, auth)
	if !strings.Contains(r6.Body.String(), "disabled") {
		t.Fatalf("禁用后状态应 disabled，body=%s", r6.Body.String())
	}
	// 投递清单（空也应 200）
	r7 := ut.PerformRequest(h.Engine, "GET", "/controlplane/webhook/deliveries", nil, auth)
	if r7.Code != http.StatusOK {
		t.Fatalf("投递清单应 200，got %d body=%s", r7.Code, r7.Body.String())
	}
	// 删除 + 再查
	r8 := ut.PerformRequest(h.Engine, "DELETE", "/controlplane/webhook/subscriptions/"+sid, nil, auth)
	if r8.Code != http.StatusOK {
		t.Fatalf("删除应 200，got %d body=%s", r8.Code, r8.Body.String())
	}
	r9 := ut.PerformRequest(h.Engine, "GET", "/controlplane/webhook/subscriptions", nil, auth)
	if strings.Contains(r9.Body.String(), "example.invalid/hook") {
		t.Fatalf("删除后列表不应含该订阅，body=%s", r9.Body.String())
	}

	// 死信重投：先造一条 failed 投递，再 replay
	ctx := context.Background()
	if err := store.EnqueueWebhookDelivery(ctx, &storage.WebhookOutDelivery{
		ID: "d1", SubscriptionID: sid, EventKey: "task:t-replay", EventType: "task.done",
		Payload: "{}", Status: storage.StatusFailed, Attempts: 5,
	}); err != nil {
		t.Fatal(err)
	}
	r10 := ut.PerformRequest(h.Engine, "POST", "/controlplane/webhook/deliveries/d1/replay", nil, auth)
	if r10.Code != http.StatusOK {
		t.Fatalf("重投应 200，got %d body=%s", r10.Code, r10.Body.String())
	}
	r11 := ut.PerformRequest(h.Engine, "GET", "/controlplane/webhook/deliveries", nil, auth)
	if !strings.Contains(r11.Body.String(), "t-replay") {
		t.Fatalf("投递清单应含重投记录，body=%s", r11.Body.String())
	}

	// 无 admin 档 → 403（换引擎，不注入 scope）
	h2 := server.New(server.WithHostPorts("127.0.0.1:0"))
	RegisterRoutes(h2, svc)
	r4 := ut.PerformRequest(h2.Engine, "GET", "/controlplane/webhook/subscriptions", nil) // 无 token
	if r4.Code != http.StatusUnauthorized {
		t.Fatalf("无 token 应 401（Bearer 先于授权门拒绝），got %d", r4.Code)
	}
}

// TestNormalizeEventTypes 空白事件类型回落 "*"（通配全部），不落空串导致订阅
// 永不匹配。
func TestNormalizeEventTypes(t *testing.T) {
	if got := normalizeEventTypes(nil); got != "*" {
		t.Fatalf("空列表应回落 \"*\": %q", got)
	}
	if got := normalizeEventTypes([]string{" ", "\t", ""}); got != "*" {
		t.Fatalf("仅空白项应回落 \"*\": %q", got)
	}
	if got := normalizeEventTypes([]string{" task.done ", "finding.created"}); got != "task.done,finding.created" {
		t.Fatalf("合法列表应去空白拼接: %q", got)
	}
}

// TestDeliveryStatusFilterValidation status 过滤值校验：拼错的 status 返回 400
// （而不是静默返回空列表误导排查）。
func TestDeliveryStatusFilterValidation(t *testing.T) {
	for _, s := range []string{"pending", "delivered", "failed"} {
		if !validDeliveryStatus(s) {
			t.Errorf("合法状态被拒绝: %q", s)
		}
	}
	for _, s := range []string{"pendin", "done", "FAILED"} {
		if validDeliveryStatus(s) {
			t.Errorf("非法状态应拒绝: %q", s)
		}
	}
	store := openBusStore(t)
	svc := &service.Service{Cfg: &config.Config{APIToken: "test-admin-token"}, Log: testBusLogger(), Store: store}
	h := server.New(server.WithHostPorts("127.0.0.1:0"))
	RegisterRoutes(h, svc)
	auth := ut.Header{Key: "Authorization", Value: "Bearer test-admin-token"}
	r1 := ut.PerformRequest(h.Engine, "GET", "/controlplane/webhook/deliveries?status=bogus", nil, auth)
	if r1.Code != http.StatusBadRequest {
		t.Fatalf("非法 status 应 400, got %d body=%s", r1.Code, r1.Body.String())
	}
	r2 := ut.PerformRequest(h.Engine, "GET", "/controlplane/webhook/deliveries?status=failed", nil, auth)
	if r2.Code != http.StatusOK {
		t.Fatalf("合法 status 应 200, got %d body=%s", r2.Code, r2.Body.String())
	}
}

// extractSubID 从列表响应里抠出第一条订阅 ID（测试用，容忍字段顺序变化）。
func extractSubID(t *testing.T, body string) string {
	t.Helper()
	i := strings.Index(body, `"id":"`)
	if i < 0 {
		t.Fatalf("响应里找不到 id 字段: %s", body)
	}
	rest := body[i+len(`"id":"`):]
	j := strings.Index(rest, `"`)
	if j <= 0 {
		t.Fatalf("id 字段未闭合: %s", body)
	}
	return rest[:j]
}

// TestStartRetryLoopNoop 起重试环不 panic 且可随 ctx 取消退出（G4 生命周期）。
func TestStartRetryLoopNoop(t *testing.T) {
	store := openBusStore(t)
	ctx, cancel := context.WithCancel(context.Background())
	StartRetryLoop(ctx, store, testBusLogger())
	cancel()                          // 立即取消，验证退出路径
	time.Sleep(50 * time.Millisecond) // 给 goroutine 退出留窗口（不 assert 时序）
}

// TestSubViewNeverLeaksSecret 凭据只进不出：列表/查询投影永远不含 Secret。
// （创建响应的一次性回显是刻意的「复制到接收端」语义，另见 createSub 注释。）
func TestSubViewNeverLeaksSecret(t *testing.T) {
	v := toSubView(storage.WebhookSubscription{
		ID: "s1", URL: "https://x.invalid/h", Secret: "topsecret", EventTypes: "*",
	})
	b, _ := json.Marshal(v)
	if strings.Contains(string(b), "topsecret") {
		t.Fatalf("投影不得含 Secret：%s", b)
	}
}

// TestValidateSubURLRedactsSecrets URL 校验失败时不得回显原始 URL（防内嵌 userinfo/query 凭证进响应或日志）。
func TestValidateSubURLRedactsSecrets(t *testing.T) {
	secretInputs := []string{
		"https://admin:super-secret-pass@example.invalid/%zz?token=tok-999",
		"ftp://admin:super-secret-pass@example.invalid/hook?token=tok-999",
		"https://admin:super-secret-pass",
	}
	for _, raw := range secretInputs {
		err := validateSubURL(raw)
		if err == nil {
			t.Fatalf("非法 URL %q 应报错", raw)
		}
		msg := err.Error()
		for _, leaked := range []string{"super-secret-pass", "tok-999", "admin:"} {
			if strings.Contains(msg, leaked) {
				t.Fatalf("校验错误泄露敏感片段 %q: %q", leaked, msg)
			}
		}
	}
}

// TestRoutesAnonymousProbe 出站订阅面匿名 401（与 service.HandRouteList 对应的
// 探针另一半——这 7 条由 webhookout.RegisterRoutes 挂载，service 包内探不到）。
func TestRoutesAnonymousProbe(t *testing.T) {
	store := openBusStore(t)
	svc := &service.Service{
		Cfg:   &config.Config{APIToken: "test-admin-token"},
		Log:   testBusLogger(),
		Store: store,
	}
	h := server.New(server.WithHostPorts("127.0.0.1:0"))
	RegisterRoutes(h, svc)
	for _, key := range []string{
		"GET /controlplane/webhook/subscriptions",
		"POST /controlplane/webhook/subscriptions",
		"DELETE /controlplane/webhook/subscriptions/1",
		"POST /controlplane/webhook/subscriptions/1/enable",
		"POST /controlplane/webhook/subscriptions/1/disable",
		"GET /controlplane/webhook/deliveries",
		"POST /controlplane/webhook/deliveries/1/replay",
	} {
		method, path, _ := strings.Cut(key, " ")
		r := ut.PerformRequest(h.Engine, method, path, nil)
		if r.Code != http.StatusUnauthorized {
			t.Errorf("🔒 出站管理面匿名可访问: %s → %d（期望 401）", key, r.Code)
		}
	}
}
