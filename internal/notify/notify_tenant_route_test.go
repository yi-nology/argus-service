package notify

import (
	"context"
	"net/http"
	"testing"

	"github.com/oekit/logx"

	"github.com/yi-nology/argus/internal/tenant"
)

// TestNotifyTenantRouteOnly 仅配置租户 octopus 路由、全局 BaseURL 空时仍能推送：
// 此前 NotifyTerminal/NotifyRaw 以 BaseURL=="" 早退，多租户部署静默丢通知。
func TestNotifyTenantRouteOnly(t *testing.T) {
	ts, cap := newNotifyServer(t, http.StatusOK)
	n := &Notifier{
		Log: logx.Nop(),
		Routes: map[string]TenantRoute{
			"tenant-a": {BaseURL: ts.URL, ChannelID: 12},
		},
	}
	ctxA := tenant.NewContext(context.Background(), "tenant-a")
	n.NotifyRaw(ctxA, "tenant-only")
	reqs := cap.snapshot()
	if len(reqs) != 1 {
		t.Fatalf("租户路由形态应发出 1 次请求, got %d", len(reqs))
	}
	if ch, _, content := decodePayload(t, reqs[0].body); ch != 12 || content != "tenant-only" {
		t.Fatalf("租户 payload 不符: channel=%d content=%q", ch, content)
	}
	// 未命中路由且无全局端点：静默 no-op（不发请求不 panic）。
	n.NotifyRaw(context.Background(), "default-no-endpoint")
	if got := len(cap.snapshot()); got != 1 {
		t.Fatalf("无可用端点不应发请求, got %d", got)
	}
}
