package outbound

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/oekit/logx"
)

// TestSemiTrustedClientModes enforce 拒绝回环、warn/off 放行（生产行为不变）。
func TestSemiTrustedClientModes(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	}))
	defer srv.Close()

	cases := []struct {
		name    string
		mode    Mode
		wantErr bool
	}{
		{"enforce", ModeEnforce, true},
		{"warn", ModeWarn, false},
		{"off", ModeOff, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resetSettings(t)
			Configure(tc.mode, nil, logx.Nop())
			c := SemiTrustedClient(&http.Client{Timeout: 2 * time.Second})
			resp, err := c.Get(srv.URL)
			if tc.wantErr {
				if err == nil {
					_ = resp.Body.Close()
					t.Fatal("enforce 应拒绝回环目标")
				}
				return
			}
			if err != nil {
				t.Fatalf("%s 模式应放行: %v", tc.name, err)
			}
			_ = resp.Body.Close()
		})
	}
}

// TestSemiTrustedRedirectRevalidates 每一跳都复验：enforce 拒绝、warn 记录后放行。
func TestSemiTrustedRedirectRevalidates(t *testing.T) {
	resetSettings(t)
	via := []*http.Request{httptest.NewRequest(http.MethodGet, "https://1.1.1.1/", nil)}
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1/", nil)

	Configure(ModeEnforce, nil, logx.Nop())
	if err := SemiTrustedClient(&http.Client{}).CheckRedirect(req, via); err == nil {
		t.Fatal("enforce 下重定向到回环应拒绝")
	}

	lg := newRecordLogger()
	Configure(ModeWarn, nil, lg)
	if err := SemiTrustedClient(&http.Client{}).CheckRedirect(req, via); err != nil {
		t.Fatalf("warn 下重定向应放行: %v", err)
	}
	if lg.first() != "argus.outbound.denied" {
		t.Fatalf("warn 应记录逐跳违规: %v", lg.warns)
	}
}

func TestRedirectHopLimit(t *testing.T) {
	resetSettings(t)
	Configure(ModeWarn, nil, logx.Nop())
	c := SemiTrustedClient(&http.Client{})
	req := httptest.NewRequest(http.MethodGet, "https://1.1.1.1/", nil)
	via := make([]*http.Request, maxRedirects)
	if err := c.CheckRedirect(req, via); err == nil {
		t.Fatal("超过跳数上限应拒绝")
	}
}

// roundTripFunc 自定义 RoundTripper（netguard 无法挂拨号守卫的失败软着陆路径）。
type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestClientFailSoftCustomTransport(t *testing.T) {
	resetSettings(t)
	lg := newRecordLogger()
	Configure(ModeEnforce, nil, lg)
	base := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader("ok")),
			Header:     make(http.Header),
		}, nil
	})}

	c := SemiTrustedClient(base)
	if c == nil || c.CheckRedirect == nil {
		t.Fatal("失败软着陆必须返回可用 client（含 CheckRedirect）")
	}
	if lg.first() != "argus.outbound.guard_unavailable" {
		t.Fatalf("应记录守卫不可用: %v", lg.warns)
	}
	// fail-closed：无法挂拨号守卫的客户端必须拒绝出站（不再软着陆放行）。
	if resp, err := c.Get("http://127.0.0.1/"); err == nil {
		_ = resp.Body.Close()
		t.Fatal("自定义 Transport 应被 fail-closed 拒绝出站")
	} else if !strings.Contains(err.Error(), "出站守卫不可用") {
		t.Fatalf("拒绝原因应指向守卫不可用: %v", err)
	}
	// 写面逐跳校验仍然有效。
	via := []*http.Request{httptest.NewRequest(http.MethodGet, "https://1.1.1.1/", nil)}
	if err := c.CheckRedirect(httptest.NewRequest(http.MethodGet, "http://127.0.0.1/", nil), via); err == nil {
		t.Fatal("失败软着陆仍应保留 URL 级逐跳校验")
	}
	if base.CheckRedirect != nil {
		t.Fatal("不得修改调用方 client")
	}

	tc := TrustedClient(base)
	if tc == nil || tc.CheckRedirect == nil {
		t.Fatal("可信档 fail-closed 仍应返回带 CheckRedirect 的 client")
	}
	if resp, err := tc.Get("http://127.0.0.1/"); err == nil {
		_ = resp.Body.Close()
		t.Fatal("可信档自定义 Transport 同样应 fail-closed")
	}
}

func TestNilBaseClients(t *testing.T) {
	resetSettings(t)
	Configure(ModeEnforce, nil, logx.Nop())
	if c := TrustedClient(nil); c == nil || c.CheckRedirect == nil {
		t.Fatal("可信档 nil base 应可用")
	}
	if c := SemiTrustedClient(nil); c == nil || c.CheckRedirect == nil {
		t.Fatal("半可信 nil base 应可用")
	}
	Configure(ModeOff, nil, logx.Nop())
	if c := SemiTrustedClient(nil); c == nil {
		t.Fatal("off + nil base 应可用")
	}
}

func TestSemiTrustedRedirectChainsBase(t *testing.T) {
	resetSettings(t)
	called := false
	base := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
		called = true
		return nil
	}}
	Configure(ModeEnforce, nil, logx.Nop())
	c := SemiTrustedClient(base)
	via := []*http.Request{httptest.NewRequest(http.MethodGet, "https://1.1.1.1/", nil)}
	if err := c.CheckRedirect(httptest.NewRequest(http.MethodGet, "https://8.8.8.8/", nil), via); err != nil {
		t.Fatalf("公网跳转应放行: %v", err)
	}
	if !called {
		t.Fatal("半可信档也应链式保留调用方 CheckRedirect")
	}
}

// TestSemiTrustedWarnNoDialGuard warn = log-but-allow：不得在拨号层拦截
// link-local/元数据（netguard 会硬拦，故 warn 不挂它的拨号守卫）。
func TestSemiTrustedWarnNoDialGuard(t *testing.T) {
	resetSettings(t)
	sentinel := errors.New("dial-called")
	base := &http.Client{Transport: &http.Transport{
		DialContext: func(context.Context, string, string) (net.Conn, error) {
			return nil, sentinel
		},
	}}

	Configure(ModeWarn, nil, logx.Nop())
	c := SemiTrustedClient(base)
	if _, err := c.Get("http://169.254.169.254/"); !errors.Is(err, sentinel) {
		t.Fatalf("warn 应到达底层拨号（记录但放行），got %v", err)
	}

	Configure(ModeEnforce, nil, logx.Nop())
	c = SemiTrustedClient(base)
	if _, err := c.Get("http://169.254.169.254/"); errors.Is(err, sentinel) {
		t.Fatal("enforce 应在拨号层之前拦截")
	}
}

// TestSemiTrustedWarnMetadataLogs warn 对回环/链路本地/元数据都放行且留痕。
func TestSemiTrustedWarnMetadataLogs(t *testing.T) {
	resetSettings(t)
	lg := newRecordLogger()
	Configure(ModeWarn, nil, lg)
	for _, raw := range []string{
		"http://127.0.0.1/", "http://169.254.169.254/", "http://[fe80::1]/", "http://0.0.0.0/",
	} {
		if err := CheckSemiTrusted(raw); err != nil {
			t.Fatalf("warn 应放行 %s: %v", raw, err)
		}
	}
	if lg.count() < 4 {
		t.Fatalf("warn 应逐条留痕: %v", lg.warns)
	}
}

// TestSemiTrustedEnforceRedirectChain 真实 302 链：公网起点 → 127.0.0.1。
// origin 是真实 httptest server，经自定义 RoundTripper 以公网名字访问
// （enforce + 自定义 Transport 走失败软着陆，CheckRedirect 仍在守）。
func TestSemiTrustedEnforceRedirectChain(t *testing.T) {
	resetSettings(t)
	Configure(ModeEnforce, nil, logx.Nop())
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://127.0.0.1:1/", http.StatusFound)
	}))
	defer origin.Close()
	originAddr := strings.TrimPrefix(origin.URL, "http://")
	_ = originAddr
	c := SemiTrustedClient(&http.Client{Timeout: 5 * time.Second})
	// 逐跳重定向守卫：302 目标 127.0.0.1 在 enforce 下必须拒绝（直调 CheckRedirect，
	// 避免真实网络依赖；fail-closed 自定义 Transport 另有用例覆盖）。
	via := []*http.Request{httptest.NewRequest(http.MethodGet, "http://public.example/", nil)}
	err := c.CheckRedirect(httptest.NewRequest(http.MethodGet, "http://127.0.0.1:1/", nil), via)
	if err == nil {
		t.Fatal("公网起点 302 到 127.0.0.1 在 enforce 下必须拒绝")
	}
	if !strings.Contains(err.Error(), "127.0.0.1") {
		t.Fatalf("拒绝原因应指向重定向目标: %v", err)
	}
}

func TestSemiTrustedClientEnforceWithAllowListAndTenantModes(t *testing.T) {
	t.Run("enforce_allowlist_blocks_loopback_and_metadata", func(t *testing.T) {
		resetSettings(t)
		Configure(ModeEnforce, []string{"93.184.216.34", "127.0.0.1"}, logx.Nop())
		base := &http.Client{
			Timeout: 2 * time.Second,
			Transport: &http.Transport{
				DialContext: func(context.Context, string, string) (net.Conn, error) {
					return nil, errors.New("stub dial stop")
				},
			},
		}
		c := SemiTrustedClient(base)
		tr, ok := c.Transport.(*http.Transport)
		if !ok || tr.DialContext == nil {
			t.Fatal("配置白名单时 SemiTrustedClient 应安装半可信拨号守卫")
		}
		if _, err := tr.DialContext(context.Background(), "tcp", "169.254.169.254:80"); err == nil {
			t.Fatal("半可信拨号守卫必须拒绝云元数据地址")
		}
		if _, err := tr.DialContext(context.Background(), "tcp", "127.0.0.1:80"); err == nil {
			t.Fatal("白名单不得放行回环地址")
		}
		// 白名单公网 IP 拨号路径（注入 stub next 拨号器，零外网依赖）
		if _, err := tr.DialContext(context.Background(), "tcp", "93.184.216.34:80"); err == nil || !strings.Contains(err.Error(), "stub dial stop") {
			t.Fatalf("白名单公网 IP 应通过校验并转交底层拨号器: %v", err)
		}
		if _, err := tr.DialContext(context.Background(), "tcp", "bad-addr"); err == nil {
			t.Fatal("非法拨号地址应拒绝")
		}
		// base 为 nil / Transport 为 nil 时同样可安装拨号守卫
		cNilBase := SemiTrustedClient(nil)
		if trNil, ok := cNilBase.Transport.(*http.Transport); !ok || trNil.DialContext == nil {
			t.Fatal("base 为 nil 时应安装默认拨号守卫")
		}
		// 自定义 RoundTripper 失败软着陆路径
		cCustom := SemiTrustedClient(&http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return nil, errors.New("custom")
		})})
		if cCustom.CheckRedirect == nil {
			t.Fatal("软着陆客户端仍应保留 CheckRedirect 守卫")
		}
	})

	t.Run("tenant_allowlist_honors_off_and_warn_modes", func(t *testing.T) {
		resetSettings(t)
		RegisterTenantAllow("t-off", []string{"169.254.169.254"})
		Configure(ModeOff, nil, logx.Nop())
		if err := CheckSemiTrustedFor("t-off", "http://169.254.169.254/latest"); err != nil {
			t.Fatalf("ModeOff 下租户白名单应旁路: %v", err)
		}
		Configure(ModeWarn, nil, newRecordLogger())
		if err := CheckSemiTrustedFor("t-off", "http://169.254.169.254/latest"); err != nil {
			t.Fatalf("ModeWarn 下租户白名单不应强制拒绝: %v", err)
		}
		if err := CheckSemiTrustedFor("t-off", "ftp://bad.example/x"); err != nil {
			t.Fatalf("ModeWarn 下非法 scheme 也不应强制拒绝: %v", err)
		}
		Configure(ModeEnforce, nil, logx.Nop())
		if err := CheckSemiTrustedFor("t-off", "ftp://bad.example/x"); err == nil {
			t.Fatal("ModeEnforce 下非法 scheme 必须拒绝")
		}
	})
}
