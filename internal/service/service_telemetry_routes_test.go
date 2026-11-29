// service_telemetry_routes_test.go —— D8 客户端遥测端点行为套件：载荷上限/
// 非法 JSON/未知 kind 归一/控制字符脱敏（与 service_telemetry_routes.go 同步）。
package service

import (
	"net/http"
	"strings"
	"testing"

	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/common/ut"
)

func telemetryEngine() *server.Hertz {
	svc := &Service{Log: testLogger{}}
	h := server.New(server.WithHostPorts("127.0.0.1:0"))
	RegisterTelemetryRoutes(h, svc)
	return h
}

func postTelemetry(h *server.Hertz, body string) int {
	return ut.PerformRequest(h.Engine, "POST", "/telemetry/client",
		&ut.Body{Body: strings.NewReader(body), Len: len(body)},
		ut.Header{Key: "Content-Type", Value: "application/json"}).Code
}

func TestClientTelemetryAccepts(t *testing.T) {
	h := telemetryEngine()
	for _, body := range []string{
		`{"kind":"boundary","message":"boom"}`,
		`{"kind":"error","message":"x","stack":"at f","url":"/tasks"}`,
		`{"kind":"unknown-kind","message":"归一为 other"}`,       // 白名单外 → other，仍收
		`{"kind":"error","message":"控\u0000制字符\t保留tab与换行\n"}`, // 控制字符剥离在日志侧，不拒收
	} {
		if code := postTelemetry(h, body); code != http.StatusOK {
			t.Fatalf("body %q: code=%d want 200", body, code)
		}
	}
}

func TestClientTelemetryRejects(t *testing.T) {
	h := telemetryEngine()
	if code := postTelemetry(h, `{not json`); code != http.StatusBadRequest {
		t.Fatalf("非法 JSON: code=%d want 400", code)
	}
	big := `{"kind":"error","message":"` + strings.Repeat("x", telemetryBodyMax) + `"}`
	if code := postTelemetry(h, big); code != http.StatusRequestEntityTooLarge {
		t.Fatalf("超限载荷: code=%d want 413", code)
	}
}

func TestSanitizeTelemetryText(t *testing.T) {
	got := sanitizeTelemetryText("a\x00b\x1bc\td\ne", 100)
	want := "abc\td\ne"
	if got != want {
		t.Fatalf("sanitize=%q want %q", got, want)
	}
	long := strings.Repeat("好", 10)
	if got := sanitizeTelemetryText(long, 4); got != "好好好好…" {
		t.Fatalf("截断=%q", got)
	}
}
