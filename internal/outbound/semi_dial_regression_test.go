// semi_dial_regression_test.go —— 半可信拨号守卫回归（#319）：
// 配置 ARGUS_OUTBOUND_ALLOW 后，非白名单与白名单 host 的实际拨号都必须按
// 零值 netguard.Allow{} 校验地址族（私网/回环/元数据全拒），且一次解析、
// 只拨已验证 IP（闭合 DNS rebinding 窗口）。
package outbound

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"sync"
	"testing"

	"github.com/oekit/logx"
)

var errDialReached = errors.New("dial reached")

type dialProbe struct {
	mu    sync.Mutex
	addrs []string
}

func (p *dialProbe) dialer() func(context.Context, string, string) (net.Conn, error) {
	return func(_ context.Context, _ string, addr string) (net.Conn, error) {
		p.mu.Lock()
		p.addrs = append(p.addrs, addr)
		p.mu.Unlock()
		return nil, errDialReached
	}
}

func (p *dialProbe) snapshot() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]string, len(p.addrs))
	copy(out, p.addrs)
	return out
}

func semiDialTransport(t *testing.T, probe *dialProbe) *http.Transport {
	t.Helper()
	c := SemiTrustedClient(&http.Client{Transport: &http.Transport{DialContext: probe.dialer()}})
	tr, ok := c.Transport.(*http.Transport)
	if !ok || tr.DialContext == nil {
		t.Fatal("SemiTrustedClient 应安装半可信拨号守卫")
	}
	return tr
}

func stubLookup(t *testing.T, fn func(host string, n int) ([]netip.Addr, error)) {
	t.Helper()
	old := lookupNetIP
	t.Cleanup(func() { lookupNetIP = old })
	calls := 0
	lookupNetIP = func(_ context.Context, _ string, host string) ([]netip.Addr, error) {
		calls++
		return fn(host, calls)
	}
}

// TestSemiTrustedDialRejectsNonAllowlistedPrivateResolution 配置了任意白名单 host
// 后，非白名单 host 在拨号层仍必须做严格地址族复核（旧实现直接复用放行私网的
// trustedDial，非白名单 host 解析到 10.x 也会被拨号）。
func TestSemiTrustedDialRejectsNonAllowlistedPrivateResolution(t *testing.T) {
	resetSettings(t)
	Configure(ModeEnforce, []string{"public.example"}, logx.Nop())
	stubLookup(t, func(string, int) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("10.0.0.5")}, nil
	})
	probe := &dialProbe{}
	tr := semiDialTransport(t, probe)
	if _, err := tr.DialContext(context.Background(), "tcp", "rebind.example:80"); err == nil {
		t.Fatal("非白名单 host 解析到私网必须在拨号层拒绝")
	} else if errors.Is(err, errDialReached) {
		t.Fatalf("守卫应在拨号前拒绝，实际到达底层拨号: %v", err)
	}
	if got := probe.snapshot(); len(got) != 0 {
		t.Fatalf("受限地址不得进入拨号: %v", got)
	}
}

// TestSemiTrustedDialAllowlistedResolvesOnceAndDialsVerifiedIP 白名单 host 发生
// DNS rebinding（首查公网、再查回环）时，只能拨首次解析并校验过的公网 IP。
func TestSemiTrustedDialAllowlistedResolvesOnceAndDialsVerifiedIP(t *testing.T) {
	resetSettings(t)
	Configure(ModeEnforce, []string{"allowlisted.example"}, logx.Nop())
	lookupCalls := 0
	var mu sync.Mutex
	old := lookupNetIP
	t.Cleanup(func() { lookupNetIP = old })
	lookupNetIP = func(_ context.Context, _ string, _ string) ([]netip.Addr, error) {
		mu.Lock()
		lookupCalls++
		n := lookupCalls
		mu.Unlock()
		if n == 1 {
			return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
		}
		return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil // rebinding 结果
	}
	probe := &dialProbe{}
	tr := semiDialTransport(t, probe)
	_, _ = tr.DialContext(context.Background(), "tcp", "allowlisted.example:80")
	mu.Lock()
	calls := lookupCalls
	mu.Unlock()
	if calls != 1 {
		t.Fatalf("拨号路径只应解析一次，实际 %d 次（rebinding 窗口）", calls)
	}
	got := probe.snapshot()
	if len(got) != 1 || got[0] != "93.184.216.34:80" {
		t.Fatalf("必须拨首次校验通过的公网 IP，实际拨号地址: %v", got)
	}
}

// TestSemiTrustedDialAllowlistNeverExemptsRestrictedAddressFamilies 白名单只豁免
// 名字层：解析到回环/私网/元数据一律拒绝，且不触达底层拨号器。
func TestSemiTrustedDialAllowlistNeverExemptsRestrictedAddressFamilies(t *testing.T) {
	cases := []string{"127.0.0.1", "10.0.0.5", "192.168.1.10", "169.254.169.254", "::1"}
	for _, ip := range cases {
		t.Run(ip, func(t *testing.T) {
			resetSettings(t)
			Configure(ModeEnforce, []string{"allowlisted.example"}, logx.Nop())
			addr := netip.MustParseAddr(ip)
			stubLookup(t, func(string, int) ([]netip.Addr, error) { return []netip.Addr{addr}, nil })
			probe := &dialProbe{}
			tr := semiDialTransport(t, probe)
			if _, err := tr.DialContext(context.Background(), "tcp", "allowlisted.example:80"); err == nil {
				t.Fatalf("白名单 host 解析到 %s 必须拒绝", ip)
			} else if errors.Is(err, errDialReached) {
				t.Fatalf("白名单 host 解析到 %s 应在拨号前拒绝: %v", ip, err)
			}
			if got := probe.snapshot(); len(got) != 0 {
				t.Fatalf("受限地址不得进入拨号: %v", got)
			}
		})
	}
}

// TestSemiTrustedDialNonAllowlistedPublicPasses 非白名单公网 host 正常通过并拨
// 已验证 IP（若未通过，则只能是底层 stub 的 errDialReached）。
func TestSemiTrustedDialNonAllowlistedPublicPasses(t *testing.T) {
	resetSettings(t)
	Configure(ModeEnforce, []string{"other.example"}, logx.Nop())
	stubLookup(t, func(string, int) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
	})
	probe := &dialProbe{}
	tr := semiDialTransport(t, probe)
	if _, err := tr.DialContext(context.Background(), "tcp", "public.example:80"); !errors.Is(err, errDialReached) {
		t.Fatalf("公网 host 应通过守卫转交底层拨号，got %v", err)
	}
	got := probe.snapshot()
	if len(got) != 1 || got[0] != "93.184.216.34:80" {
		t.Fatalf("应拨已验证公网 IP，实际: %v", got)
	}
}

// TestSemiTrustedDialNonAllowlistedPublicIPLiteralPasses 非白名单公网 IP 字面量
// 直接校验后拨同一 IP（不经 DNS）。
func TestSemiTrustedDialNonAllowlistedPublicIPLiteralPasses(t *testing.T) {
	resetSettings(t)
	Configure(ModeEnforce, []string{"other.example"}, logx.Nop())
	stubLookup(t, func(string, int) ([]netip.Addr, error) {
		return nil, errors.New("IP 字面量不应触发 DNS")
	})
	probe := &dialProbe{}
	tr := semiDialTransport(t, probe)
	if _, err := tr.DialContext(context.Background(), "tcp", "93.184.216.34:80"); !errors.Is(err, errDialReached) {
		t.Fatalf("公网 IP 字面量应通过守卫转交底层拨号，got %v", err)
	}
	got := probe.snapshot()
	if len(got) != 1 || got[0] != "93.184.216.34:80" {
		t.Fatalf("应拨已校验 IP 字面量，实际: %v", got)
	}
}

// TestSemiTrustedDialNonAllowlistedResolveFailureFailsClosed 非白名单域名解析失败：
// fail-closed 拒绝且不触及底层拨号。
func TestSemiTrustedDialNonAllowlistedResolveFailureFailsClosed(t *testing.T) {
	resetSettings(t)
	Configure(ModeEnforce, []string{"other.example"}, logx.Nop())
	stubLookup(t, func(string, int) ([]netip.Addr, error) {
		return nil, errors.New("dns failure")
	})
	probe := &dialProbe{}
	tr := semiDialTransport(t, probe)
	if _, err := tr.DialContext(context.Background(), "tcp", "broken.example:80"); err == nil {
		t.Fatal("解析失败必须 fail-closed")
	} else if errors.Is(err, errDialReached) {
		t.Fatalf("解析失败不应进入拨号: %v", err)
	}
	if got := probe.snapshot(); len(got) != 0 {
		t.Fatalf("解析失败不得拨号: %v", got)
	}
}

// TestSemiTrustedClientInstallsDefaultDialerWhenBaseTransportHasNoDialContext
// base Transport 未自定义 DialContext 时，白名单档拨号守卫应补默认拨号器。
func TestSemiTrustedClientInstallsDefaultDialerWhenBaseTransportHasNoDialContext(t *testing.T) {
	resetSettings(t)
	Configure(ModeEnforce, []string{"other.example"}, logx.Nop())
	c := SemiTrustedClient(&http.Client{Transport: &http.Transport{}})
	tr, ok := c.Transport.(*http.Transport)
	if !ok || tr.DialContext == nil {
		t.Fatal("半可信拨号守卫必须安装 DialContext")
	}
}
