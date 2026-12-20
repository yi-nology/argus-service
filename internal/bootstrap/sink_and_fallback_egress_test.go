package bootstrap

import (
	"testing"

	"github.com/oekit/logx"
	"github.com/yi-nology/argus/internal/config"
)

func TestBuildSinkReporterGlobalAndTenantRoutes(t *testing.T) {
	if rep := buildSinkReporter(&config.Config{}, logx.Nop()); rep != nil {
		t.Fatalf("全局与租户均未配置 sink 时应返回 nil")
	}
	// 仅配置租户路由（全局 ARGUS_SINK_URL 为空）时也必须初始化 Reporter 与 Routes map。
	cfgTenantOnly := &config.Config{
		TenantProfiles: map[string]config.TenantProfile{
			"t1": {Sink: config.TenantEndpoint{URL: "https://sink.t1.example/hook", Token: "tok1"}},
			"t2": {},
		},
	}
	rep := buildSinkReporter(cfgTenantOnly, logx.Nop())
	if rep == nil {
		t.Fatal("存在租户 sink.url 时不应返回 nil")
	}
	if rep.URL != "" {
		t.Fatalf("全局 URL 应为空, got %q", rep.URL)
	}
	if got, ok := rep.Routes["t1"]; !ok || got.URL != "https://sink.t1.example/hook" || got.Token != "tok1" {
		t.Fatalf("租户路由未正确写入: %+v", rep.Routes)
	}
	if _, ok := rep.Routes["t2"]; ok {
		t.Fatal("未配 sink.url 的租户不应进入 Routes")
	}
}

func TestBuildGenerateChainBlocksUnauthorizedFallbackEgress(t *testing.T) {
	t.Setenv("ARGUS_LLM_EGRESS_CONSENT", "deny")
	cfg := &config.Config{}
	cfg.LLM.BaseURL = "http://127.0.0.1:11434/v1"
	cfg.LLM.APIKey = "k1"
	cfg.LLM.Model = "m1"
	cfg.LLM.FallbackBaseURL = "https://external.example.com/v1"
	cfg.LLM.FallbackAPIKey = "k2"
	cfg.LLM.FallbackModel = "m2"

	m := &Models{}
	_, err := m.buildGenerateChain(t.Context(), cfg, logx.Nop(), nil)
	if err == nil {
		t.Fatal("ARGUS_LLM_EGRESS_CONSENT=deny 时应拒绝外部 FallbackBaseURL")
	}
}
