package main

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"testing"

	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/common/ut"

	"github.com/yi-nology/argus/internal/config"
	"github.com/yi-nology/argus/internal/service"
	"github.com/yi-nology/argus/internal/storage"
)

// TestReadyzDecoupledFromLLM 验证 /readyz 只检 db 硬依赖：外部 LLM 不可达时
// 仍返回 200（Pod 不被 K8s 摘除），/health/deps 如实上报 llm=degraded。
func TestReadyzDecoupledFromLLM(t *testing.T) {
	store, err := storage.Open(filepath.Join(t.TempDir(), "readyz.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	cfg := &config.Config{
		Addr:     "127.0.0.1:0",
		LLM:      config.LLMConfig{BaseURL: "http://127.0.0.1:1"}, // 不可达本地端口
		APIToken: "test-token",
	}
	_ = llmReachableCached(context.Background(), cfg.LLM.BaseURL)

	h := server.New()
	svc := &service.Service{Store: store, Cfg: cfg}
	registerCustom(h, store, cfg, svc)

	// /readyz 在 LLM 不可达时必须仍为 200
	w1 := ut.PerformRequest(h.Engine, "GET", "/readyz", nil)
	if w1.Code != http.StatusOK {
		t.Fatalf("/readyz 在外部 LLM 不可达时应返回 200，实际=%d body=%s", w1.Code, w1.Body.String())
	}

	// /health/deps 如实上报依赖状态
	w2 := ut.PerformRequest(h.Engine, "GET", "/health/deps", nil)
	if w2.Code != http.StatusOK {
		t.Fatalf("/health/deps 应返回 200，实际=%d body=%s", w2.Code, w2.Body.String())
	}
	var deps map[string]string
	if err := json.Unmarshal(w2.Body.Bytes(), &deps); err != nil {
		t.Fatalf("解析 /health/deps 失败: %v body=%s", err, w2.Body.String())
	}
	if deps["db"] != "ok" || deps["llm"] != "degraded" {
		t.Fatalf("/health/deps 期望 db=ok llm=degraded，实际=%+v", deps)
	}
}
