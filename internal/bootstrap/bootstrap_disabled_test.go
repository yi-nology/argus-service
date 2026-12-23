package bootstrap

import (
	"strings"
	"sync"
	"testing"

	"github.com/oekit/logx"

	"github.com/yi-nology/argus/internal/config"
	"github.com/yi-nology/argus/internal/plugin"
)

// warnRecLog 记录 Warn 事件名（嵌入 logx.Nop 继承其余方法）。
type warnRecLog struct {
	logx.Logger
	mu    sync.Mutex
	warns []string
}

func (l *warnRecLog) Warn(msg string, _ ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.warns = append(l.warns, msg)
}

func (l *warnRecLog) has(msg string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, w := range l.warns {
		if w == msg {
			return true
		}
	}
	return false
}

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

// TestBuildRegistryDisabledRemoteMissingEndpointNoWarn 配置显式停用的 remote 插件缺
// endpoint（如模板里的 frontend-visual）不再刷 remote_skipped WARN；启用态仍告警。
func TestBuildRegistryDisabledRemoteMissingEndpointNoWarn(t *testing.T) {
	log := &warnRecLog{Logger: logx.Nop()}
	pf := &plugin.PluginsFile{Agents: []plugin.AgentDecl{
		{Name: "visual-disabled", Kind: "remote", Protocol: "a2a", Enabled: boolPtr(false)},
		{Name: "visual-enabled", Kind: "remote", Protocol: "a2a"},
	}}
	reg, _, err := BuildRegistry(&Deps{Cfg: &config.Config{}, Log: log, Plugins: pf})
	if err != nil {
		t.Fatalf("BuildRegistry: %v", err)
	}
	for _, name := range []string{"visual-disabled", "visual-enabled"} {
		got, ok := reg.Get(name)
		if !ok {
			t.Fatalf("%s 未注册", name)
		}
		if got.Enabled || !got.Unavailable {
			t.Errorf("%s Enabled=%v Unavailable=%v, want false/true", name, got.Enabled, got.Unavailable)
		}
		if !strings.Contains(got.UnavailableReason, "endpoint") {
			t.Errorf("%s UnavailableReason=%q 应说明 endpoint 未配置", name, got.UnavailableReason)
		}
	}
	if log.has("argus.bootstrap.remote_skipped_disabled") {
		t.Error("停用插件不应走 WARN 路径")
	}
	// 启用态仍必须留 WARN（只跳过显式停用）
	countSkipped := 0
	for _, w := range log.warns {
		if w == "argus.bootstrap.remote_skipped" {
			countSkipped++
		}
	}
	if countSkipped != 1 {
		t.Fatalf("启用态缺 endpoint 应告警 1 次，got %d (%v)", countSkipped, log.warns)
	}
}
