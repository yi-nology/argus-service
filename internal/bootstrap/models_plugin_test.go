package bootstrap

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cloudwego/eino/schema"
	"github.com/oagentkit/llm"
	"github.com/oekit/concurrency/ratelimit"
	"github.com/oekit/logx"

	"github.com/yi-nology/argus/internal/config"
	"github.com/yi-nology/argus/internal/plugin"
)

func pluginModelTestCfg(profiles map[string]config.ModelProfile) *config.Config {
	return &config.Config{
		LLM: config.LLMConfig{
			BaseURL: "http://127.0.0.1:1/v1", APIKey: "main-key", Model: "main-model",
			Timeout: time.Second, ContextToken: 16000, MaxTokens: 1024,
			LLMResilienceRetries: 1, LLMResilienceBaseDelay: time.Millisecond,
			LLMResilienceMaxDelay: time.Millisecond,
		},
		ModelProfiles: profiles,
	}
}

func openAITestServer(t *testing.T, gotAuth, gotModel *string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req struct {
			Model string `json:"model"`
		}
		_ = json.Unmarshal(body, &req)
		if gotAuth != nil {
			*gotAuth = r.Header.Get("Authorization")
		}
		if gotModel != nil {
			*gotModel = req.Model
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"cmpl-1","object":"chat.completion","created":1,"model":"ok","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`))
	}))
}

// TestBuildPluginModelUsesProfileEndpointAndSharesLimiter 验证插件级模型：
// 1) 使用档案 endpoint/api_key/model；2) 共享 Models.Limiter（不绕过全局限速）；
// 3) 生成链仍带出站审计包装。
func TestBuildPluginModelUsesProfileEndpointAndSharesLimiter(t *testing.T) {
	var gotAuth, gotModel string
	srv := openAITestServer(t, &gotAuth, &gotModel)
	defer srv.Close()

	cfg := pluginModelTestCfg(map[string]config.ModelProfile{
		"fast": {Model: "fast-model", BaseURL: srv.URL + "/v1", APIKey: "fast-key", ContextTokens: 32000},
	})
	lim := ratelimit.NewTokenBucketFloat(100, 1)
	d := &Deps{Cfg: cfg, Log: logx.Nop(), Models: &Models{Limiter: lim}}
	pm, err := d.buildPluginModel(context.Background(), "correctness", "fast")
	if err != nil {
		t.Fatalf("buildPluginModel: %v", err)
	}
	if pm.Name != "fast-model" || pm.Profile != "fast" || pm.React == nil {
		t.Fatalf("插件模型栈失真: %+v", pm)
	}
	inner := unwrapEgressGen(pm.Generator)
	c, ok := inner.(*llm.Client)
	if !ok {
		t.Fatalf("无降级时生成链应为 *llm.Client（经 egress 包装），got %T", inner)
	}
	if c.Limiter != lim {
		t.Fatal("插件生成链未共享全局 Limiter（多模型会绕过 ARGUS_LLM_RATE_LIMIT）")
	}
	// 用合法消息实际触发一次 HTTP 调用，核对 endpoint 与模型名。
	msg, err := pm.Generator.Generate(context.Background(), "R4", testUserMessages("hi"))
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	if msg == nil || !strings.Contains(msg.Content, "ok") {
		t.Fatalf("Generate 响应异常: %+v", msg)
	}
	if gotAuth != "Bearer fast-key" || gotModel != "fast-model" {
		t.Fatalf("请求未使用档案端点/模型: auth=%q model=%q", gotAuth, gotModel)
	}
}

func TestBuildPluginModelEgressBlocked(t *testing.T) {
	t.Setenv("ARGUS_LLM_EGRESS_CONSENT", "deny")
	cfg := pluginModelTestCfg(map[string]config.ModelProfile{
		"remote": {Model: "m", BaseURL: "http://example.invalid/v1", APIKey: "k"},
	})
	d := &Deps{Cfg: cfg, Log: logx.Nop()}
	if _, err := d.buildPluginModel(context.Background(), "correctness", "remote"); err == nil ||
		!strings.Contains(err.Error(), "出站未授权") {
		t.Fatalf("外部端点应被出站同意门拦截, got %v", err)
	}
}

func TestBuildRegistryPluginModelUnavailable(t *testing.T) {
	t.Setenv("ARGUS_LLM_EGRESS_CONSENT", "deny")
	cfg := pluginModelTestCfg(map[string]config.ModelProfile{
		"remote": {Model: "m", BaseURL: "http://example.invalid/v1", APIKey: "k"},
	})
	enabled := true
	ocrBin := filepath.Join(t.TempDir(), "ocr")
	if err := os.Symlink("/bin/echo", ocrBin); err != nil {
		t.Fatal(err)
	}
	pf := &plugin.PluginsFile{Agents: []plugin.AgentDecl{
		{Name: "security", Kind: "builtin", Skills: []string{plugin.SkillCodeReview}, Model: "remote", Enabled: &enabled},
		{Name: "ocr", Kind: "cli", Cmd: []string{ocrBin, "review"}, Model: "remote"},
	}}
	reg, _, err := BuildRegistry(&Deps{Cfg: cfg, Log: logx.Nop(), Plugins: pf})
	if err != nil {
		t.Fatalf("BuildRegistry: %v", err)
	}
	for _, name := range []string{"security", "ocr"} {
		got, ok := reg.Get(name)
		if !ok {
			t.Fatalf("%s 未注册", name)
		}
		if got.Enabled || !got.Unavailable || !strings.Contains(got.UnavailableReason, "出站未授权") {
			t.Fatalf("%s 应因模型端点未授权不可用: %+v", name, got)
		}
	}
}

// testUserMessages 构造最小 Chat 消息。
func testUserMessages(content string) []*schema.Message {
	return []*schema.Message{{Role: schema.User, Content: content}}
}

// TestBuildModelsStageProfileUsesEndpointAndModel 验证阶段覆盖引用模型档案时
// 走档案的 endpoint/api_key/model（而非全局 OPENAI_*）。
func TestBuildModelsStageProfileUsesEndpointAndModel(t *testing.T) {
	var gotAuth, gotModel string
	srv := openAITestServer(t, &gotAuth, &gotModel)
	defer srv.Close()
	cfg := &config.Config{
		LLM: config.LLMConfig{
			BaseURL: "http://127.0.0.1:1/v1", APIKey: "main-key", Model: "main-model",
			Timeout: time.Second, ContextToken: 16000, MaxTokens: 1024,
			LLMResilienceRetries: 1, LLMResilienceBaseDelay: time.Millisecond,
			LLMResilienceMaxDelay: time.Millisecond,
		},
		ModelProfiles: map[string]config.ModelProfile{
			"r3prof": {Model: "r3-profile-model", BaseURL: srv.URL + "/v1", APIKey: "r3-key", ContextTokens: 64000},
		},
		StageModelR3: &config.StageOverride{Model: "r3prof"},
	}
	m, err := BuildModels(context.Background(), cfg, logx.Nop())
	if err != nil {
		t.Fatalf("BuildModels: %v", err)
	}
	if m.R3 == nil {
		t.Fatal("R3 阶段覆盖缺失")
	}
	msg, err := m.R3.Generate(context.Background(), testUserMessages("hi"))
	if err != nil {
		t.Fatalf("R3 Generate: %v", err)
	}
	if msg == nil || !strings.Contains(msg.Content, "ok") {
		t.Fatalf("R3 响应异常: %+v", msg)
	}
	if gotAuth != "Bearer r3-key" || gotModel != "r3-profile-model" {
		t.Fatalf("阶段模型未使用档案端点/模型: auth=%q model=%q", gotAuth, gotModel)
	}
}

func TestLoadPluginsFileAcceptsModelField(t *testing.T) {
	path := writePluginsYAML(t, `
agents:
  - name: security
    kind: builtin
    model: fast
`)
	pf, err := plugin.LoadPluginsFile(path)
	if err != nil {
		t.Fatalf("严格解析应接受 model 字段: %v", err)
	}
	if len(pf.Agents) != 1 || pf.Agents[0].Model != "fast" {
		t.Fatalf("model 字段解析失真: %+v", pf.Agents)
	}
}
