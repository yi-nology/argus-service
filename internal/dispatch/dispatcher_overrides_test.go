// dispatcher_overrides_test.go —— 覆盖层生效语义（v9.4.0 /agents 能力开关，v9.4.0
// 拍板语义：unavailable 恒不可救活；可用插件覆盖行接管生效值——含开「yaml 停用但
// 可用」）；全局停用压过按仓 use（先全局后按仓）。
package dispatch

import (
	"context"
	"testing"

	"github.com/oekit/logx"

	"github.com/yi-nology/argus/internal/plugin"
)

func withUnavailable(r *Registration) { r.Unavailable = true }

// 装配 enabled + 覆盖停用 → 不入选，且压过按仓 use 白名单（先全局后按仓）。
func TestSelectOverridesDisableBeatsUse(t *testing.T) {
	d := NewDispatcher(NewRegistry(), logx.Nop()).
		WithEnabledOverrides(func(context.Context) map[string]bool {
			return map[string]bool{"security": false}
		})
	_ = d.reg.Register(reg("security", []string{"security"}))
	_ = d.reg.Register(reg("correctness", []string{"correctness"}))

	pr := &plugin.PRContext{Platform: "gitea"}
	rc := &plugin.RepoConfig{Use: []string{"security", "correctness"}}
	sel := d.SelectCtx(context.Background(), pr, nil, []string{"security", "correctness"}, rc)
	if len(sel) != 1 || sel[0].Reg.Manifest.Name != "correctness" {
		t.Fatalf("覆盖停用应压过 use 只选 correctness，got %v", selNames(sel))
	}
}

// 覆盖救不活 unavailablePlugin：Enabled=false + Unavailable=true + 覆盖 true
// 仍不入选（运行期必报错的插件不允许从控制台救活——fail-closed）。
func TestSelectOverridesCannotResurrectUnavailable(t *testing.T) {
	d := NewDispatcher(NewRegistry(), logx.Nop()).
		WithEnabledOverrides(func(context.Context) map[string]bool {
			return map[string]bool{"ocr": true}
		})
	_ = d.reg.Register(reg("ocr", []string{"review"}, withDisabled, withUnavailable))

	pr := &plugin.PRContext{Platform: "gitea"}
	sel := d.SelectCtx(context.Background(), pr, nil, []string{"review"}, nil)
	if len(sel) != 0 {
		t.Fatalf("unavailable 不可被覆盖救活，got %v", selNames(sel))
	}
}

// 可开「yaml 显式停用但可用」的插件（v9.4.0 拍板语义）：装配 false + 可用 +
// 覆盖 true → 入选。
func TestSelectOverridesResurrectYAMLDisabled(t *testing.T) {
	d := NewDispatcher(NewRegistry(), logx.Nop()).
		WithEnabledOverrides(func(context.Context) map[string]bool {
			return map[string]bool{"frontend-visual": true}
		})
	_ = d.reg.Register(reg("frontend-visual", []string{"visual"}, withDisabled))

	pr := &plugin.PRContext{Platform: "gitea"}
	sel := d.SelectCtx(context.Background(), pr, nil, []string{"visual"}, nil)
	if len(sel) != 1 {
		t.Fatalf("覆盖应可开 yaml 停用但可用的插件，got %v", selNames(sel))
	}
}

// provider 未注入（nil）= 无覆盖层，装配值即生效值（既有语义不变）。
func TestSelectOverridesNilProviderKeepsAssemblySemantics(t *testing.T) {
	d := NewDispatcher(NewRegistry(), logx.Nop())
	_ = d.reg.Register(reg("security", []string{"security"}))
	pr := &plugin.PRContext{Platform: "gitea"}
	sel := d.SelectCtx(context.Background(), pr, nil, []string{"security"}, nil)
	if len(sel) != 1 {
		t.Fatalf("无覆盖层应按装配值入选，got %v", selNames(sel))
	}
}
