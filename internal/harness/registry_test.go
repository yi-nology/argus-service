package harness

import (
	"context"
	"testing"

	"github.com/yi-nology/argus/internal/plugin"
)

type stubHarness struct{ name string }

func (s stubHarness) Describe(context.Context) (Manifest, error) {
	return Manifest{Name: s.name}, nil
}

func (s stubHarness) Health(context.Context) (Health, error) { return Health{OK: true}, nil }

func (s stubHarness) Start(context.Context, Request) (Handle, error) { return Handle{}, nil }

func (s stubHarness) Get(context.Context, string) (State, error) { return State{}, nil }

func (s stubHarness) Watch(context.Context, string, string) (<-chan Event, error) {
	ch := make(chan Event)
	close(ch)
	return ch, nil
}

func (s stubHarness) Cancel(context.Context, string) (bool, error) { return false, nil }

func (s stubHarness) Result(context.Context, string) (Result, error) { return Result{}, nil }

var _ Harness = stubHarness{}

func TestRegistry(t *testing.T) {
	r := NewRegistry()
	if err := r.Register("codex", stubHarness{name: "codex"}); err != nil {
		t.Fatalf("登记失败：%v", err)
	}
	if err := r.Register("claude", stubHarness{name: "claude"}); err != nil {
		t.Fatalf("登记失败：%v", err)
	}
	if _, ok := r.Get("codex"); !ok {
		t.Fatal("codex 应可查到")
	}
	if _, ok := r.Get("missing"); ok {
		t.Fatal("未登记的名字不应命中")
	}
	names := r.Names()
	if len(names) != 2 || names[0] != "claude" || names[1] != "codex" {
		t.Fatalf("Names 应字典序返回，得到 %v", names)
	}
}

func TestRegistryRejects(t *testing.T) {
	r := NewRegistry()
	cases := []struct {
		name string
		reg  string
		h    Harness
	}{
		{"空名字", " ", stubHarness{}},
		{"nil harness", "x", nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if err := r.Register(c.reg, c.h); err == nil {
				t.Fatal("非法登记被放行")
			}
		})
	}
	if err := r.Register("dup", stubHarness{}); err != nil {
		t.Fatal(err)
	}
	if err := r.Register("dup", stubHarness{}); err == nil {
		t.Fatal("重复登记应拒绝（静默覆盖会让 review_harness 指向非预期执行体）")
	}
	var nilReg *Registry
	if _, ok := nilReg.Get("x"); ok {
		t.Fatal("nil 登记簿不应命中")
	}
	if err := nilReg.Register("x", stubHarness{}); err == nil {
		t.Fatal("nil 登记簿应报错")
	}
	if got := nilReg.Names(); got != nil {
		t.Fatalf("nil 登记簿 Names 应为 nil，得到 %v", got)
	}
}

func TestFromPluginNil(t *testing.T) {
	if h := FromPlugin(nil); h != nil {
		t.Fatal("nil 插件应返回 nil 包装")
	}
	var h *PluginHarness
	if _, err := h.Describe(context.Background()); err == nil {
		t.Fatal("nil 包装 Describe 应报错")
	}
	if _, err := h.Start(context.Background(), Request{ExecutionID: "x"}); err == nil {
		t.Fatal("nil 包装 Start 应报错")
	}
	if _, err := h.Cancel(context.Background(), "x"); err == nil {
		t.Fatal("nil 包装 Cancel 应报错")
	}
	if h := FromPlugin(&noopPlugin{}); h == nil {
		t.Fatal("非 nil 插件应返回包装")
	}
}

type noopPlugin struct{}

func (noopPlugin) Manifest() plugin.AgentManifest { return plugin.AgentManifest{Name: "noop"} }

func (noopPlugin) Invoke(context.Context, plugin.Task) (plugin.Result, error) {
	return plugin.Result{}, nil
}
