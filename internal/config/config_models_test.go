package config

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLoadModelProfilesInlineAndResolve(t *testing.T) {
	t.Setenv("ARGUS_MODEL_PROFILES", `{
		"fast": {"model":"fast-m","base_url":"http://fast/v1","api_key":"fk","context_tokens":64000,"max_tokens":2048,"timeout":"45s"},
		"alias": {"model":"deep-m"}
	}`)
	cfg := &Config{
		LLM: LLMConfig{
			BaseURL: "http://main/v1", APIKey: "mk", Model: "main-m",
			ContextToken: 128000, MaxTokens: 4096, Timeout: 300 * time.Second,
		},
	}
	cfg.ModelProfiles = LoadModelProfiles(os.Getenv("ARGUS_MODEL_PROFILES"))
	if len(cfg.ModelProfiles) != 2 {
		t.Fatalf("profiles = %+v, want 2", cfg.ModelProfiles)
	}
	r := ResolveModelRef(cfg, "fast", 0)
	if r.Profile != "fast" || r.Model != "fast-m" || r.BaseURL != "http://fast/v1" ||
		r.APIKey != "fk" || r.ContextTokens != 64000 || r.MaxTokens != 2048 ||
		r.Timeout != 45*time.Second {
		t.Fatalf("fast 解析失真: %+v", r)
	}
	if got := ResolvedMaxTokensParam(cfg, r); got != 2048 {
		t.Fatalf("MaxTokensParam = %d, want 2048", got)
	}
	// 显式阶段窗口覆盖档案窗口。
	if got := ResolveModelRef(cfg, "fast", 32000); got.ContextTokens != 32000 {
		t.Fatalf("显式窗口应覆盖档案: %+v", got)
	}

	// 档案空项继承全局。
	a := ResolveModelRef(cfg, "alias", 0)
	if a.Profile != "alias" || a.Model != "deep-m" || a.BaseURL != "http://main/v1" ||
		a.APIKey != "mk" || a.ContextTokens != 128000 || a.MaxTokens != 4096 ||
		a.Timeout != 300*time.Second {
		t.Fatalf("alias 继承失真: %+v", a)
	}

	// 未命中档案 → 字面模型名，继承全局端点/密钥。
	lit := ResolveModelRef(cfg, "literal-m", 0)
	if lit.Profile != "" || lit.Model != "literal-m" || lit.BaseURL != "http://main/v1" || lit.APIKey != "mk" {
		t.Fatalf("字面模型解析失真: %+v", lit)
	}
	// 档案不配 model → 沿用全局模型名。
	cfg.ModelProfiles["nomodel"] = ModelProfile{BaseURL: "http://other/v1"}
	nm := ResolveModelRef(cfg, "nomodel", 0)
	if nm.Profile != "nomodel" || nm.Model != "main-m" || nm.BaseURL != "http://other/v1" || nm.APIKey != "mk" {
		t.Fatalf("空 model 档案应继承全局模型名: %+v", nm)
	}
}

func TestLoadModelProfilesFileAndInvalidEntries(t *testing.T) {
	path := filepath.Join(t.TempDir(), "models.json")
	raw := `{
		"good": {"model":"g","timeout":"30s"},
		"bad-timeout": {"model":"b","timeout":"nope"},
		"bad name": {"model":"x"},
		"": {"model":"y"}
	}`
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	got := LoadModelProfiles(path)
	if len(got) != 1 {
		t.Fatalf("只应保留合法条目: %+v", got)
	}
	if p, ok := got["good"]; !ok || p.Model != "g" || p.TimeoutDuration() != 30*time.Second {
		t.Fatalf("good 解析失真: %+v", p)
	}
}

func TestLoadModelProfilesBadJSONDoesNotLeakSecret(t *testing.T) {
	const secret = "sk-super-secret-model-key"
	old := os.Stderr
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stderr = w
	defer func() { os.Stderr = old }()
	got := LoadModelProfiles(`{"bad": {"model": "x", "api_key": "` + secret + `"`)
	_ = w.Close()
	var buf bytes.Buffer
	_, _ = io.Copy(&buf, r)
	if got != nil {
		t.Fatalf("坏 JSON 应回落 nil: %+v", got)
	}
	if strings.Contains(buf.String(), secret) {
		t.Fatalf("告警不得泄露档案密钥: %s", buf.String())
	}
}

func TestLoadCoreConfigLoadsModelProfiles(t *testing.T) {
	t.Setenv("ARGUS_MODEL_PROFILES", `{"fast":{"model":"fast-m"}}`)
	cfg := loadCoreConfig()
	if cfg.ModelProfiles == nil || cfg.ModelProfiles["fast"].Model != "fast-m" {
		t.Fatalf("loadCoreConfig 未装载 ModelProfiles: %+v", cfg.ModelProfiles)
	}
}
