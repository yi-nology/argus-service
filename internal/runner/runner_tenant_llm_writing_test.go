package runner

import (
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
	"github.com/oagentkit/llm"

	"github.com/yi-nology/argus/internal/config"
	"github.com/yi-nology/argus/internal/domain"
	"github.com/yi-nology/argus/internal/plugin"
	"github.com/yi-nology/argus/internal/reportmode"
	"github.com/yi-nology/argus/internal/storage"
	"github.com/yi-nology/argus/internal/tenant"
)

type stubTenantGen struct {
	reply     string
	calls     atomic.Int32
	usedTotal atomic.Int64
	perCall   int64
}

func (g *stubTenantGen) Generate(_ context.Context, _ string, _ []*schema.Message) (*schema.Message, error) {
	g.calls.Add(1)
	g.usedTotal.Add(g.perCall)
	return &schema.Message{Role: schema.Assistant, Content: g.reply}, nil
}
func (g *stubTenantGen) GenerateJSON(context.Context, string, []*schema.Message, any) error {
	return nil
}
func (g *stubTenantGen) UsedTokens() int               { return int(g.usedTotal.Load()) }
func (g *stubTenantGen) RawModel() model.BaseChatModel { return nil }

var _ llm.Generator = (*stubTenantGen)(nil)

// TestWritingAndDecisionTenantLLMIsolation 验证决策简报与 diff 预审均按租户走
// modelBundle(ctx) 而非全局 r.LLM，且单任务 Token 取增量而非进程全局累计值。
func TestWritingAndDecisionTenantLLMIsolation(t *testing.T) {
	r, store, _ := budgetTestRunner(t)
	globalGen := &stubTenantGen{reply: "GLOBAL", perCall: 50}
	globalGen.usedTotal.Store(1000) // 模拟全局已累计消耗
	tenantGen := &stubTenantGen{reply: "### 风险摘要\n租户A专属输出", perCall: 42}
	tenantGen.usedTotal.Store(500) // 模拟租户A历史已累计消耗

	r.LLM = globalGen
	r.TenantStacks = map[string]*ModelBundle{
		"tenant-a": {LLM: tenantGen, ModelName: "tenant-a-model"},
	}

	ctxA := tenant.NewContext(context.Background(), "tenant-a")

	// 1. 决策简报走租户 A 模型
	pr := prContextStub()
	pr.Body = "新增租户隔离配置"
	brief := r.buildDecisionReport(ctxA, storageTaskStub(), pr, workflowOutStub(),
		taskKnobs{reportMode: reportmode.Both})
	if !strings.Contains(brief, "租户A专属输出") {
		t.Fatalf("DecisionBrief 未命中租户 A 模型: %q", brief)
	}
	if globalGen.calls.Load() != 0 {
		t.Fatalf("DecisionBrief 不得调用全局 r.LLM，calls=%d", globalGen.calls.Load())
	}

	// 2. diff 预审走租户 A 模型，且落库 Tokens 为单次增量 42 而非历史累计 542
	task := storage.NewTask(domain.TaskKindDiffPreview, "local", "acme", "app", "0")
	task.ID = "dp-tenant-a"
	task.TenantID = "tenant-a"
	artBytes, _ := json.Marshal(map[string]string{plugin.ArtifactDiffInput: "+fmt.Println(1)"})
	task.ArtifactsJSON = string(artBytes)
	if err := store.CreateTask(ctxA, task); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := store.ClaimNextPending(ctxA); err != nil || !ok {
		t.Fatalf("claim failed: ok=%v err=%v", ok, err)
	}
	if err := r.runDiffPreview(ctxA, task, nil, time.Now()); err != nil {
		t.Fatalf("runDiffPreview: %v", err)
	}
	if globalGen.calls.Load() != 0 {
		t.Fatalf("runDiffPreview 不得调用全局 r.LLM，calls=%d", globalGen.calls.Load())
	}
	got, err := store.GetTask(ctxA, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.TokensUsed != 42 {
		t.Fatalf("单任务 TokensUsed 应为本次增量 42，而非全局累计值，got=%d", got.TokensUsed)
	}

	// 3. 无 LLM 装配时不 panic
	rNil := &Runner{Cfg: &config.Config{}}
	if err := rNil.runDiffPreview(ctxA, task, nil, time.Now()); err == nil {
		t.Fatal("未配置 LLM 时 runDiffPreview 应返回显式错误而非静默或 panic")
	}
}
