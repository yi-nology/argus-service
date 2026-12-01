package service

import (
	"context"
	"net/http"
	"path/filepath"
	"testing"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"

	argus "github.com/yi-nology/argus/biz/model/argus"
	"github.com/yi-nology/argus/internal/argusctx"
	"github.com/yi-nology/argus/internal/storage"
)

func TestRequiredScopeConsoleAskRead(t *testing.T) {
	for _, tc := range []struct{ method, path string }{
		{"POST", "/ask/stream"},
		{"GET", "/ask/history"},
		{"POST", "/ask/session/clear"},
	} {
		if got := requiredScope(tc.method, tc.path); got != "read" {
			t.Errorf("%s %s scope=%q want read", tc.method, tc.path, got)
		}
	}
}

func TestConsoleAskStream_PrecheckErrors(t *testing.T) {
	s := &Service{}
	ctx := ContextWithScope(context.Background(), "read")

	if code, _, run := s.ConsoleAskStream(ctx, &argus.ConsoleAskStreamRequest{}); code != http.StatusBadRequest || run != nil {
		t.Fatalf("空参应 400: code=%d hasRun=%v", code, run != nil)
	}
	req := &argus.ConsoleAskStreamRequest{
		Platform: "gitea", Owner: "o", Repo: "r", Number: "1", Question: "hi",
	}
	if code, _, run := s.ConsoleAskStream(ctx, req); code != http.StatusServiceUnavailable || run != nil {
		t.Fatalf("无 Store 应 503: code=%d hasRun=%v", code, run != nil)
	}
}

type consoleAskStubModel struct{}

func (m *consoleAskStubModel) Generate(context.Context, []*schema.Message, ...model.Option) (*schema.Message, error) {
	return schema.AssistantMessage("ok", nil), nil
}
func (m *consoleAskStubModel) Stream(context.Context, []*schema.Message, ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	return schema.StreamReaderFromArray([]*schema.Message{
		{Role: schema.Assistant, ReasoningContent: "内部推理", Content: ""},
		{Role: schema.Assistant, Content: "流式答案正文"},
	}), nil
}
func (m *consoleAskStubModel) WithTools([]*schema.ToolInfo) (model.ToolCallingChatModel, error) {
	return m, nil
}

func TestConsoleAsk_HistoryClearAndReasoningAuthz(t *testing.T) {
	store, err := storage.Open(filepath.Join(t.TempDir(), "console_ask.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer func() { _ = store.Close() }()

	s := &Service{
		Store: store,
		SDK:   &argusctx.SDKCtx{},
		Model: &consoleAskStubModel{},
	}

	req := &argus.ConsoleAskStreamRequest{
		Platform: "gitea", Owner: "acme", Repo: "app", Number: "9", Question: "有什么高危问题？",
	}

	// 普通 read 档：收不到 reasoning 帧，但收到 text 帧且会话落库。
	readCtx := ContextWithSession(ContextWithScope(context.Background(), "read"), "alice", "viewer")
	code, reason, run := s.ConsoleAskStream(readCtx, req)
	if code != http.StatusOK || run == nil {
		t.Fatalf("read precheck failed: code=%d reason=%q", code, reason)
	}
	var readFrames []ConsoleAskFrame
	ans, err := run(readCtx, func(f ConsoleAskFrame) { readFrames = append(readFrames, f) })
	if err != nil || ans != "流式答案正文" {
		t.Fatalf("run read: ans=%q err=%v", ans, err)
	}
	for _, f := range readFrames {
		if f.Type == "delta" && f.Phase == "reasoning" {
			t.Fatalf("read 档不得收到 reasoning 帧: %+v", f)
		}
	}

	// admin 档：默认可收到 reasoning 帧。
	adminCtx := ContextWithSession(ContextWithScope(context.Background(), "admin"), "boss", "admin")
	code, _, runAdmin := s.ConsoleAskStream(adminCtx, req)
	if code != http.StatusOK || runAdmin == nil {
		t.Fatalf("admin precheck failed: code=%d", code)
	}
	var adminReasoning bool
	if _, err := runAdmin(adminCtx, func(f ConsoleAskFrame) {
		if f.Type == "delta" && f.Phase == "reasoning" {
			adminReasoning = true
		}
	}); err != nil {
		t.Fatalf("run admin: %v", err)
	}
	if !adminReasoning {
		t.Fatal("admin 档应收到 reasoning 帧")
	}

	// 历史回灌：alice 有 1 轮，且与 boss 隔离；清空后归零。
	histReq := &argus.ConsoleAskHistoryRequest{Platform: "gitea", Owner: "acme", Repo: "app", Number: "9"}
	hResp, hCode := s.ConsoleAskHistory(readCtx, histReq)
	if hCode != http.StatusOK || !hResp.Ok || len(hResp.Turns) != 1 {
		t.Fatalf("alice history: code=%d resp=%+v", hCode, hResp)
	}

	cResp, cCode := s.ConsoleAskSessionClear(readCtx, &argus.ConsoleAskClearRequest{
		Platform: "gitea", Owner: "acme", Repo: "app", Number: "9",
	})
	if cCode != http.StatusOK || !cResp.Cleared {
		t.Fatalf("clear: code=%d resp=%+v", cCode, cResp)
	}
	hAfter, _ := s.ConsoleAskHistory(readCtx, histReq)
	if len(hAfter.Turns) != 0 {
		t.Fatalf("清空后应为 0 轮: %+v", hAfter.Turns)
	}
	// boss 历史不受 alice 清空影响
	bossAfter, _ := s.ConsoleAskHistory(adminCtx, histReq)
	if len(bossAfter.Turns) != 1 {
		t.Fatalf("boss 历史应保留 1 轮: %+v", bossAfter.Turns)
	}
}
