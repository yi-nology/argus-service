package dispatch

import (
	"context"
	"strings"
	"testing"

	"github.com/oekit/logx"

	"github.com/yi-nology/argus/internal/plugin"
)

type selStubPlugin struct{}

func (selStubPlugin) Manifest() plugin.AgentManifest { return plugin.AgentManifest{Name: "x"} }

func (selStubPlugin) Invoke(context.Context, plugin.Task) (plugin.Result, error) {
	return plugin.Result{}, nil
}

func TestHarnessSelection(t *testing.T) {
	reg := NewRegistry()
	mustReg := func(name string, enabled, unavailable bool, reason string) {
		if err := reg.Register(&Registration{
			Manifest:          plugin.AgentManifest{Name: name},
			Plugin:            selStubPlugin{},
			Enabled:           enabled,
			Unavailable:       unavailable,
			UnavailableReason: reason,
		}); err != nil {
			t.Fatal(err)
		}
	}
	mustReg("ok", true, false, "")
	mustReg("off", false, false, "")
	mustReg("broken", true, true, "二进制缺失")
	d := NewDispatcher(reg, logx.Nop())
	ctx := context.Background()

	sel, err := d.HarnessSelection(ctx, "ok")
	if err != nil || sel.Reason != "delegated" || sel.Reg.Manifest.Name != "ok" {
		t.Fatalf("合法选择失真：%+v err=%v", sel, err)
	}
	if _, err := d.HarnessSelection(ctx, "missing"); err == nil || !strings.Contains(err.Error(), "未装配") {
		t.Fatalf("未装配应报错：%v", err)
	}
	if _, err := d.HarnessSelection(ctx, "off"); err == nil || !strings.Contains(err.Error(), "已禁用") {
		t.Fatalf("禁用应报错：%v", err)
	}
	if _, err := d.HarnessSelection(ctx, "broken"); err == nil || !strings.Contains(err.Error(), "二进制缺失") {
		t.Fatalf("不可用应带原因：%v", err)
	}
	if _, err := d.HarnessSelection(ctx, " "); err == nil {
		t.Fatal("空名字应报错")
	}
	var nilD *Dispatcher
	if _, err := nilD.HarnessSelection(ctx, "ok"); err == nil {
		t.Fatal("nil Dispatcher 应报错")
	}

	// 覆盖层同源：yaml 停用 + 覆盖启用 → 放行；覆盖停用 → 拦截。
	d.WithEnabledOverrides(func(context.Context) map[string]bool {
		return map[string]bool{"off": true, "ok": false}
	})
	if _, err := d.HarnessSelection(ctx, "off"); err != nil {
		t.Fatalf("覆盖启用应放行：%v", err)
	}
	if _, err := d.HarnessSelection(ctx, "ok"); err == nil || !strings.Contains(err.Error(), "已禁用") {
		t.Fatalf("覆盖停用应拦截：%v", err)
	}
}
