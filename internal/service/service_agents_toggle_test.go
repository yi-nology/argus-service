// service_agents_toggle_test.go —— 插件能力开关写路径校验链 + ListAgents 联动（v9.4.0）。
package service

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	argus "github.com/yi-nology/argus/biz/model/argus"
	"github.com/yi-nology/argus/internal/dispatch"
	"github.com/yi-nology/argus/internal/plugin"
	"github.com/yi-nology/argus/internal/storage"
)

func toggleTestService(t *testing.T) *Service {
	t.Helper()
	st, err := storage.Open(filepath.Join(t.TempDir(), "toggle.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	reg := dispatch.NewRegistry()
	_ = reg.Register(&dispatch.Registration{
		Manifest: plugin.AgentManifest{Name: "security", Skills: []string{"security"}},
		Plugin:   nopAgentPlugin("security"),
		Enabled:  true,
	})
	_ = reg.Register(&dispatch.Registration{
		Manifest:          plugin.AgentManifest{Name: "ocr", Skills: []string{"review"}},
		Plugin:            nopAgentPlugin("ocr"),
		Enabled:           false,
		Unavailable:       true,
		UnavailableReason: "可执行文件不存在: ocr",
	})
	// yaml 显式停用但可用（v9.4.0 拍板语义：覆盖层可开）
	_ = reg.Register(&dispatch.Registration{
		Manifest: plugin.AgentManifest{Name: "yamloff", Skills: []string{"visual"}},
		Plugin:   nopAgentPlugin("yamloff"),
		Enabled:  false,
	})
	return &Service{Store: st, Registry: reg, Log: testLogger{}}
}

func nopAgentPlugin(name string) plugin.AgentPlugin { return toggleNopPlugin{name: name} }

type toggleNopPlugin struct{ name string }

func (p toggleNopPlugin) Manifest() plugin.AgentManifest {
	return plugin.AgentManifest{Name: p.name}
}
func (p toggleNopPlugin) Invoke(_ context.Context, _ plugin.Task) (plugin.Result, error) {
	return plugin.Result{}, nil
}

// 非 admin（ci 档）→ 403。
func TestSetAgentEnabledForbidden(t *testing.T) {
	s := toggleTestService(t)
	ctx := ContextWithScope(context.Background(), "ci")
	_, status := s.SetAgentEnabled(ctx, "security", false, "")
	if status != 403 {
		t.Fatalf("ci 档应 403，got %d", status)
	}
}

// 未知名 → 404（不泄露存在性差异没有意义——registry 全量可观测）。
func TestSetAgentEnabledUnknownName(t *testing.T) {
	s := toggleTestService(t)
	_, status := s.SetAgentEnabled(adminCtx(), "no-such-plugin", false, "")
	if status != 404 {
		t.Fatalf("未知名应 404，got %d", status)
	}
}

// unavailable 插件 → 409 带装配期原因（fail-closed：不允许控制台救活）。
func TestSetAgentEnabledUnavailableRejected(t *testing.T) {
	s := toggleTestService(t)
	resp, status := s.SetAgentEnabled(adminCtx(), "ocr", true, "")
	if status != 409 {
		t.Fatalf("unavailable 应 409，got %d", status)
	}
	m, ok := resp.(map[string]any)
	if !ok || !strings.Contains(m["error"].(string), "可执行文件不存在") {
		t.Fatalf("409 应带装配期原因，got %+v", resp)
	}
}

// admin + 可用插件 → 200 且覆盖行回读一致（生效语义源）。
func TestSetAgentEnabledWritesOverride(t *testing.T) {
	s := toggleTestService(t)
	resp, status := s.SetAgentEnabled(adminCtx(), "security", false, "止损临时关")
	if status != 200 {
		t.Fatalf("admin 应 200，got %d", status)
	}
	typed, ok := resp.(*argus.SetAgentEnabledResponse)
	if !ok || typed.Name != "security" || typed.Enabled {
		t.Fatalf("回显不符: %+v", resp)
	}
	ov, err := s.Store.GetPluginOverrides(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if v, ok := ov["security"]; !ok || v {
		t.Fatalf("覆盖行应 security=false，got %v", ov)
	}
}

// 可开「yaml 停用但可用」（v9.4.0 拍板语义）：toggle on → 覆盖行接管生效值。
func TestSetAgentEnabledResurrectYAMLDisabled(t *testing.T) {
	s := toggleTestService(t)
	_, status := s.SetAgentEnabled(adminCtx(), "yamloff", true, "临时启用")
	if status != 200 {
		t.Fatalf("yaml 停用但可用的插件应可开，got %d", status)
	}
	resp := s.ListAgents(context.Background(), "", "", "")
	for _, a := range resp.Agents {
		if a.Name == "yamloff" {
			if !a.Enabled || a.Override == nil || !*a.Override {
				t.Fatalf("yamloff 应生效启用并回显 override=true: %+v", a)
			}
			return
		}
	}
	t.Fatal("yamloff 未出现在清单")
}

// ListAgents 联动：覆盖停用 → DTO.Enabled=false + Override=false；unavailable
// → UnavailableReason 透传。
func TestListAgentsReflectsOverrides(t *testing.T) {
	s := toggleTestService(t)
	if _, status := s.SetAgentEnabled(adminCtx(), "security", false, ""); status != 200 {
		t.Fatalf("seed toggle: %d", status)
	}
	resp := s.ListAgents(context.Background(), "", "", "")
	byName := map[string]*argus.AgentManifestDTO{}
	for _, a := range resp.Agents {
		byName[a.Name] = a
	}
	sec := byName["security"]
	if sec == nil || sec.Enabled || sec.Override == nil || *sec.Override {
		t.Fatalf("security 应生效停用并回显 override=false: %+v", sec)
	}
	ocr := byName["ocr"]
	if ocr == nil || ocr.Enabled || ocr.UnavailableReason == nil || *ocr.UnavailableReason == "" {
		t.Fatalf("ocr 应保持装配停用（覆盖救不活）并透传原因: %+v", ocr)
	}
}
