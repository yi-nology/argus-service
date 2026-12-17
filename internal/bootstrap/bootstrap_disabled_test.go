package bootstrap

import (
	"testing"

	"github.com/oekit/logx"

	"github.com/yi-nology/argus/internal/config"
	"github.com/yi-nology/argus/internal/plugin"
)

// TestBuildRegistryHonorsDisabledForAvailableVariants 配置 enabled:false 的可用
// cli/remote 插件必须保持停用（修复工厂可用性覆盖配置开关的回归）。
func TestBuildRegistryHonorsDisabledForAvailableVariants(t *testing.T) {
	pf := &plugin.PluginsFile{Agents: []plugin.AgentDecl{
		{Name: "cli-disabled", Kind: "cli", Cmd: []string{"/bin/echo"}, Enabled: boolPtr(false)},
		{Name: "remote-disabled", Kind: "remote", Protocol: "a2a", Endpoint: "http://127.0.0.1:1", Enabled: boolPtr(false)},
	}}
	reg, _, err := BuildRegistry(&Deps{Cfg: &config.Config{}, Log: logx.Nop(), Plugins: pf})
	if err != nil {
		t.Fatalf("BuildRegistry: %v", err)
	}
	for _, name := range []string{"cli-disabled", "remote-disabled"} {
		got, ok := reg.Get(name)
		if !ok {
			t.Fatalf("%s 未注册", name)
		}
		if got.Enabled {
			t.Errorf("%s Enabled = true, want false（配置显式停用）", name)
		}
		if got.Unavailable {
			t.Errorf("%s Unavailable = true, want false（插件本身可用，只是配置停用）", name)
		}
	}
}
