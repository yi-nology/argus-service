package adapter_cli

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/oekit/logx"

	"github.com/yi-nology/argus/internal/plugin"
)

func TestOCRModelArgsReplacesAndAppends(t *testing.T) {
	argv := []string{"ocr", "review", "--model", "old", "--model=also-old"}
	got := ocrModelArgs(argv, &ModelConfig{Model: "new-model"})
	joined := strings.Join(got, " ")
	if strings.Contains(joined, "old") {
		t.Fatalf("应替换全部旧 --model: %v", got)
	}
	if strings.Count(joined, "new-model") != 2 {
		t.Fatalf("应同时替换两种写法: %v", got)
	}
	appended := ocrModelArgs([]string{"ocr", "review"}, &ModelConfig{Model: "new-model"})
	if appended[len(appended)-2] != "--model" || appended[len(appended)-1] != "new-model" {
		t.Fatalf("缺省应追加 --model: %v", appended)
	}
	// --model 后紧跟另一个 flag 时应插入值而不是覆盖该 flag。
	ins := ocrModelArgs([]string{"ocr", "review", "--model", "--format", "json"}, &ModelConfig{Model: "m"})
	if strings.Join(ins, " ") != "ocr review --model m --format json" {
		t.Fatalf("flag 插入位置错误: %v", ins)
	}
}

func TestMergeOCRModelEnvOverridesAndDropsStaleToken(t *testing.T) {
	env := []string{
		"PATH=/bin",
		"OCR_LLM_URL=http://host/v1",
		"OCR_LLM_TOKEN=host-token",
		"OCR_LLM_MODEL=host-model",
		"OCR_LLM_PROTOCOL=anthropic",
		"OCR_USE_ANTHROPIC=1",
	}
	got := mergeOCRModelEnv(env, &ModelConfig{BaseURL: "http://profile/v1", APIKey: "profile-key", Model: "profile-model"})
	joined := strings.Join(got, "\n")
	for _, want := range []string{"OCR_LLM_URL=http://profile/v1", "OCR_LLM_TOKEN=profile-key", "OCR_LLM_MODEL=profile-model", "OCR_LLM_PROTOCOL=openai"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("缺少 %q: %v", want, got)
		}
	}
	for _, bad := range []string{"host-token", "host-model", "http://host/v1", "OCR_USE_ANTHROPIC"} {
		if strings.Contains(joined, bad) {
			t.Fatalf("应覆盖/移除旧配置 %q: %v", bad, got)
		}
	}
	// 档案无 token 时必须移除宿主 token（避免把宿主密钥发给档案端点）。
	noTok := mergeOCRModelEnv(env, &ModelConfig{BaseURL: "http://profile/v1", Model: "m"})
	if strings.Contains(strings.Join(noTok, "\n"), "host-token") {
		t.Fatalf("无 token 档案不得复用宿主 token: %v", noTok)
	}
}

// TestInvoke_OCRModelOverride 验证 CLI OCR 插件级 model 覆盖 env 与 cmd --model。
func TestInvoke_OCRModelOverride(t *testing.T) {
	t.Setenv("OCR_LLM_URL", "http://host/v1")
	t.Setenv("OCR_LLM_TOKEN", "host-token")
	t.Setenv("OCR_LLM_MODEL", "host-model")
	t.Setenv("OCR_LLM_PROTOCOL", "")
	t.Setenv("OCR_USE_ANTHROPIC", "")
	dir := t.TempDir()
	probePath := filepath.Join(dir, "probe.txt")
	ocrBin := filepath.Join(dir, "ocr")
	script := `#!/bin/sh
printf 'ARGS=%s\nURL=%s\nTOK=%s\nMOD=%s\nPROTO=%s\n' "$*" "$OCR_LLM_URL" "$OCR_LLM_TOKEN" "$OCR_LLM_MODEL" "$OCR_LLM_PROTOCOL" > "` + probePath + `"
OUT=""
prev=""
for a in "$@"; do
  [ "$prev" = "--output" ] && OUT="$a"
  prev="$a"
done
JSON='{"status":"success","summary":{"total_tokens":10},"comments":[]}'
if [ -n "$OUT" ]; then printf '%s' "$JSON" > "$OUT"; else printf '%s' "$JSON"; fi
`
	if err := os.WriteFile(ocrBin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	fp := &fakePool{dir: dir}
	p := New(
		plugin.AgentManifest{Name: "ocr", Timeout: 30 * time.Second},
		[]string{ocrBin, "review", "--format", "json", "--model", "qwen3.8-flash-2"},
		"full",
		[]string{"OCR_LLM_URL", "OCR_LLM_TOKEN", "OCR_LLM_MODEL", "OCR_LLM_PROTOCOL"},
		fp, logx.Nop(),
		WithModel(ModelConfig{BaseURL: "http://profile/v1", APIKey: "profile-key", Model: "profile-model"}),
	)
	task := plugin.Task{PR: plugin.PRContext{
		Platform: "gitlab", Owner: "o", Repo: "r", Number: "1",
		BaseBranch: "main", DefaultBranch: "main", HeadSHA: "abc", Title: "t",
	}}
	if _, err := p.Invoke(context.Background(), task); err != nil {
		t.Fatalf("Invoke: %v", err)
	}
	b, err := os.ReadFile(probePath)
	if err != nil {
		t.Fatal(err)
	}
	probe := string(b)
	for _, want := range []string{
		"--model profile-model",
		"URL=http://profile/v1",
		"TOK=profile-key",
		"MOD=profile-model",
		"PROTO=openai",
	} {
		if !strings.Contains(probe, want) {
			t.Fatalf("probe 缺少 %q；实际:\n%s", want, probe)
		}
	}
	if strings.Contains(probe, "qwen3.8-flash-2") || strings.Contains(probe, "host-token") {
		t.Fatalf("旧模型/宿主 token 不应残留: %s", probe)
	}
}
