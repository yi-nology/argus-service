// egress_consent_test.go —— 同意门 + 出站审计的覆盖补齐。
//
// 背景：internal/egress 的 AuditLLM / CheckLLMConsent / hostOf 三个函数此前
// **零覆盖**（出站治理面自 5be6908 引入后没有配套测试）⇒ 包覆盖率被摊薄到
// 0.745，低于基线 0.755 ⇒ 覆盖率棘轮（make cover）红。
// 这里补的是「本来就该有」的用例：同意门是启动期安全闸，出站审计是对外可归因
// 的事实来源，两者都该有行为断言，而不只是行覆盖。
package egress

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/oekit/logx"
)

// nopLog 零输出 logger（形态抄 internal/notify/notify_test.go 的既有写法）。
type nopLog struct{}

func (nopLog) Debug(string, ...any)  {}
func (nopLog) Info(string, ...any)   {}
func (nopLog) Warn(string, ...any)   {}
func (nopLog) Error(string, ...any)  {}
func (nopLog) Debugf(string, ...any) {}
func (nopLog) Infof(string, ...any)  {}
func (nopLog) Warnf(string, ...any)  {}
func (nopLog) Errorf(string, ...any) {}

func (nopLog) CtxDebug(context.Context, string, ...any)  {}
func (nopLog) CtxInfo(context.Context, string, ...any)   {}
func (nopLog) CtxWarn(context.Context, string, ...any)   {}
func (nopLog) CtxError(context.Context, string, ...any)  {}
func (nopLog) CtxDebugf(context.Context, string, ...any) {}
func (nopLog) CtxInfof(context.Context, string, ...any)  {}
func (nopLog) CtxWarnf(context.Context, string, ...any)  {}
func (nopLog) CtxErrorf(context.Context, string, ...any) {}

func (nopLog) WithCtx(context.Context) logx.Logger { return nopLog{} }
func (nopLog) WithService(string) logx.Logger      { return nopLog{} }
func (nopLog) WithAttrs(...logx.Attr) logx.Logger  { return nopLog{} }
func (nopLog) WithGroup(string) logx.Logger        { return nopLog{} }
func (nopLog) SetLevel(logx.Level)                 {}

var _ logx.Logger = nopLog{}

// recLog 记录 Warn/Info 调用（用于断言「告警真的发出」而不只是行覆盖）。
type recLog struct {
	nopLog
	mu    sync.Mutex
	warns []string
	infos []string
}

func (r *recLog) Warn(msg string, kv ...any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.warns = append(r.warns, fmt.Sprintf("%s %v", msg, kv))
}

func (r *recLog) Info(msg string, kv ...any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.infos = append(r.infos, fmt.Sprintf("%s %v", msg, kv))
}

func (r *recLog) warnSnapshot() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.warns...)
}

func (r *recLog) infoSnapshot() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.infos...)
}

var _ logx.Logger = (*recLog)(nil)

// resetConsentOnce 把「启动告警只打一次」的闸复位（进程级单例，包内可见）。
func resetConsentOnce() { consentOnce = sync.Once{} }

// TestCheckLLMConsentLoopback 免检：loopback 端点在任何模式下都放行。
func TestCheckLLMConsentLoopback(t *testing.T) {
	for _, mode := range []string{ConsentAllow, ConsentDeny, ConsentRequire, ConsentYes} {
		t.Setenv(ConsentEnv, mode)
		ok, reason := CheckLLMConsent(logx.Nop(), "http://127.0.0.1:11434/v1")
		if !ok {
			t.Errorf("mode=%s loopback 应放行，实际拒绝：%s", mode, reason)
		}
		if reason != "" {
			t.Errorf("mode=%s loopback 不应有拒绝理由，实际 %q", mode, reason)
		}
	}
}

// TestCheckLLMConsentDenyExternal deny 模式：外部端点被拒，且告警可归因。
func TestCheckLLMConsentDenyExternal(t *testing.T) {
	t.Setenv(ConsentEnv, ConsentDeny)
	resetConsentOnce()
	rec := &recLog{}
	ok, reason := CheckLLMConsent(rec, "https://api.openai.com/v1")
	if ok {
		t.Fatalf("deny 模式外部端点应被拒，实际放行")
	}
	if !strings.Contains(reason, ConsentDeny) {
		t.Errorf("拒绝理由应点名 %s，实际 %q", ConsentDeny, reason)
	}
	warns := rec.warnSnapshot()
	if len(warns) != 1 || !strings.Contains(warns[0], "argus.egress.consent_denied") {
		t.Fatalf("应恰好打一条 consent_denied 告警，实际 %v", warns)
	}
	if !strings.Contains(warns[0], "api.openai.com") {
		t.Errorf("告警应带端点主机名（可归因），实际 %q", warns[0])
	}
}

// TestCheckLLMConsentRequireNeedsYes require 模式：未显式 yes 时外部端点被拒。
func TestCheckLLMConsentRequireNeedsYes(t *testing.T) {
	t.Setenv(ConsentEnv, ConsentRequire)
	resetConsentOnce()
	ok, reason := CheckLLMConsent(logx.Nop(), "https://api.openai.com/v1")
	if ok {
		t.Fatalf("require 且未设 yes 时外部端点应被拒")
	}
	if !strings.Contains(reason, ConsentRequire) {
		t.Errorf("拒绝理由应点名 %s，实际 %q", ConsentRequire, reason)
	}
}

// TestCheckLLMConsentAllowWarnsOnce allow + 外部端点：放行但打一次启动告警。
//
// 「只打一次」是本函数的关键语义（consentOnce）——多打即日志噪声，少打即
// 「未显式同意」这条运营提示丢失。
func TestCheckLLMConsentAllowWarnsOnce(t *testing.T) {
	t.Setenv(ConsentEnv, "")
	resetConsentOnce()
	rec := &recLog{}
	ok, reason := CheckLLMConsent(rec, "https://api.openai.com/v1")
	if !ok {
		t.Fatalf("allow 模式外部端点应放行，实际拒绝：%s", reason)
	}
	if reason != "" {
		t.Errorf("allow 模式放行不应带理由，实际 %q", reason)
	}
	warns := rec.warnSnapshot()
	if len(warns) != 1 || !strings.Contains(warns[0], "argus.egress.consent_not_explicit") {
		t.Fatalf("应恰好打一条 consent_not_explicit 告警，实际 %v", warns)
	}
	// 第二次调用不再重复告警（consentOnce 语义）。
	if _, _ = CheckLLMConsent(rec, "https://api.openai.com/v1"); len(rec.warnSnapshot()) != 1 {
		t.Fatalf("启动告警只应打一次，实际 %d 条", len(rec.warnSnapshot()))
	}
}

// TestCheckLLMConsentNilLogger nil logger 不 panic（bootstrap 允许无日志装配）。
func TestCheckLLMConsentNilLogger(t *testing.T) {
	t.Setenv(ConsentEnv, "")
	resetConsentOnce()
	ok, _ := CheckLLMConsent(nil, "https://api.openai.com/v1")
	if !ok {
		t.Fatalf("allow 模式应放行")
	}
	// deny 分支同样容忍 nil logger。
	t.Setenv(ConsentEnv, ConsentDeny)
	resetConsentOnce()
	if ok, _ := CheckLLMConsent(nil, "https://api.openai.com/v1"); ok {
		t.Fatalf("deny 模式应拒绝")
	}
}

// TestAuditLLM 出站审计：落 stage + 字节数 + sha256 前 16 hex，**不落原文**。
func TestAuditLLM(t *testing.T) {
	// nil logger 时 no-op，不 panic。
	AuditLLM(nil, "review", []byte("hello"))

	rec := &recLog{}
	AuditLLM(rec, "review", []byte("hello"))
	infos := rec.infoSnapshot()
	if len(infos) != 1 || !strings.Contains(infos[0], "argus.egress.llm") {
		t.Fatalf("应恰好打一条 argus.egress.llm 审计，实际 %v", infos)
	}
	entry := infos[0]
	if !strings.Contains(entry, "review") {
		t.Errorf("审计应带 stage，实际 %q", entry)
	}
	if !strings.Contains(entry, "5") {
		t.Errorf("审计应带 payload 字节数 5，实际 %q", entry)
	}
	if !strings.Contains(entry, "sha256_16") {
		t.Errorf("审计应带 sha256_16，实际 %q", entry)
	}
	// 纪律：只落元数据不落原文。
	if strings.Contains(entry, "hello") {
		t.Errorf("审计不得落 payload 原文，实际 %q", entry)
	}
}

// TestHostOf 主机名提取：解析失败给可归因的占位（fail-closed 方向）。
func TestHostOf(t *testing.T) {
	cases := map[string]string{
		"https://api.openai.com/v1": "api.openai.com",
		"http://127.0.0.1:8080/v1":  "127.0.0.1",
		"://bad":                    "(unparsable)",
	}
	for in, want := range cases {
		if got := hostOf(in); got != want {
			t.Errorf("hostOf(%q)=%q want %q", in, got, want)
		}
	}
}
