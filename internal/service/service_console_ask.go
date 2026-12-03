// service_console_ask.go —— 控制台问答工作台 HTTP 面（v9.5.0；read 档）。
// SSE 传输面在 biz/handler（hertzsse，同 events_service.go 分层）；本层产帧/语义：
// 授权收口、会话键组装、请求级流式挂接（浅拷贝 qa.Engine 设 DeltaSink/ToolEvents）。

package service

import (
	"context"
	"net/http"
	"strings"
	"time"

	argus "github.com/yi-nology/argus/biz/model/argus"
	"github.com/yi-nology/argus/internal/plugin"
	"github.com/yi-nology/argus/internal/qa"
)

// 控制台流式问答 SSE 帧事件名常量（避开 storage 任务状态词表，语义清晰）。
const (
	ConsoleAskFrameDelta = "delta"
	ConsoleAskFrameTool  = "tool"
	ConsoleAskFrameFinal = "final"
	ConsoleAskFrameError = "error"
)

// ConsoleAskFrame SSE 帧（data: JSON；SSE event 名 = Type）。
// delta=增量/快照；tool=取证调用（工具名+耗时+错误）；final=终稿全文；error=流中失败。
type ConsoleAskFrame struct {
	Type       string `json:"type"`
	Phase      string `json:"phase,omitempty"`     // reasoning | text
	Iteration  int    `json:"iteration,omitempty"` // 环节内轮次（从 1 起）
	Seq        int    `json:"seq,omitempty"`       // >0 增量；0 = 权威快照
	Final      bool   `json:"final,omitempty"`     // 权威快照或收口残尾
	Text       string `json:"text,omitempty"`
	Tool       string `json:"tool,omitempty"`        // tool 帧专用
	DurationMs int64  `json:"duration_ms,omitempty"` // tool 帧专用
	ToolError  string `json:"error,omitempty"`       // tool 帧专用（工具错误回注）
	Answer     string `json:"answer,omitempty"`      // done 帧：终稿全文
	Message    string `json:"message,omitempty"`     // error 帧：原因
}

// ConsoleAskSink 帧出口（drain 循环内同步回调——单 goroutine 契约；handler 侧
// 以互斥锁与 keepalive 协程串行化写帧）。
type ConsoleAskSink func(ConsoleAskFrame)

// ConsoleAskStream 预检（校验/授权/装配）并返回流式执行闭包。
// status != http.StatusOK 时 run 为 nil——流未开启，handler 走标准 JSON 错误
// （前端可解析非 SSE 响应报错）；status == 200 时 handler 开 SSE 通道再调 run。
func (s *Service) ConsoleAskStream(ctx context.Context, req *argus.ConsoleAskStreamRequest) (int, string, func(context.Context, ConsoleAskSink) (string, error)) {
	platform := strings.TrimSpace(req.GetPlatform())
	owner := strings.TrimSpace(req.GetOwner())
	repo := strings.TrimSpace(req.GetRepo())
	number := strings.TrimSpace(req.GetNumber())
	question := strings.TrimSpace(req.GetQuestion())
	if platform == "" || owner == "" || repo == "" || number == "" || question == "" {
		return http.StatusBadRequest, "platform/owner/repo/number/question 必填", nil
	}
	if !s.Authorize(ctx, platform, owner, repo) {
		return http.StatusForbidden, errRepoDenied, nil
	}
	if s.Store == nil {
		return http.StatusServiceUnavailable, "存储未装配", nil
	}
	baseEng := s.qa()
	if baseEng.Model == nil && baseEng.QAModel == nil {
		return http.StatusServiceUnavailable, "未配置 LLM 模型，暂无法问答", nil
	}
	user, _, _ := SessionFromContext(ctx)

	run := func(runCtx context.Context, sink ConsoleAskSink) (string, error) {
		eng := *baseEng // 浅拷贝：流式出口请求级挂接（Engine 字段装配后只读）
		eng.DeltaSink = func(_ context.Context, _, _, _, _ string, d plugin.AgentDelta) {
			// reset = 整程重来的内部边界：终稿快照会整段重发，对帧面无意义不外发
			if strings.EqualFold(d.Phase, "reset") {
				return
			}
			// reasoning 帧沿用 /events 的既有授权策略（AuthorizeDeltaPhase，缺省 admin 档）
			if strings.EqualFold(d.Phase, "reasoning") && !s.AuthorizeDeltaPhase(runCtx, "reasoning") {
				return
			}
			sink(ConsoleAskFrame{
				Type:      ConsoleAskFrameDelta,
				Phase:     d.Phase,
				Iteration: d.Iteration,
				Seq:       d.Seq,
				Final:     d.Final,
				Text:      d.Text,
			})
		}
		eng.ToolEvents = func(name string, dur time.Duration, err error) {
			f := ConsoleAskFrame{Type: ConsoleAskFrameTool, Tool: name, DurationMs: dur.Milliseconds()}
			if err != nil {
				f.ToolError = err.Error()
			}
			sink(f)
		}
		return eng.AnswerConsole(runCtx, user, platform, owner, repo, number, question)
	}
	return http.StatusOK, "", run
}

// ConsoleAskHistory 会话历史回灌（v9.5.0）：当前登录用户 × PR 的历史轮次 + 滚动摘要。
func (s *Service) ConsoleAskHistory(ctx context.Context, req *argus.ConsoleAskHistoryRequest) (*argus.ConsoleAskHistoryResponse, int) {
	platform := strings.TrimSpace(req.GetPlatform())
	owner := strings.TrimSpace(req.GetOwner())
	repo := strings.TrimSpace(req.GetRepo())
	number := strings.TrimSpace(req.GetNumber())
	if platform == "" || owner == "" || repo == "" || number == "" {
		return nil, http.StatusBadRequest
	}
	if !s.Authorize(ctx, platform, owner, repo) {
		return nil, http.StatusForbidden
	}
	if s.Store == nil {
		return &argus.ConsoleAskHistoryResponse{
			Ok:      false,
			Turns:   []*argus.ConsoleAskTurn{},
			Message: "存储未装配",
		}, http.StatusServiceUnavailable
	}
	user, _, _ := SessionFromContext(ctx)
	key := qa.ConsoleSessionKey(user, platform, owner, repo, number)
	turns, summary := s.qa().SessionHistory(ctx, key)
	out := make([]*argus.ConsoleAskTurn, 0, len(turns))
	for _, t := range turns {
		var at *string
		if t.At != "" {
			at = strPtr(t.At)
		}
		out = append(out, &argus.ConsoleAskTurn{
			Question: t.Question,
			Answer:   t.Answer,
			At:       at,
		})
	}
	var sumPtr *string
	if summary != "" {
		sumPtr = strPtr(summary)
	}
	return &argus.ConsoleAskHistoryResponse{
		Ok:      true,
		Turns:   out,
		Summary: sumPtr,
		Message: "ok",
	}, http.StatusOK
}

// ConsoleAskSessionClear 清空会话（幂等：行不存在也是成功；租户作用域真删）。
func (s *Service) ConsoleAskSessionClear(ctx context.Context, req *argus.ConsoleAskClearRequest) (*argus.ConsoleAskClearResponse, int) {
	platform := strings.TrimSpace(req.GetPlatform())
	owner := strings.TrimSpace(req.GetOwner())
	repo := strings.TrimSpace(req.GetRepo())
	number := strings.TrimSpace(req.GetNumber())
	if platform == "" || owner == "" || repo == "" || number == "" {
		return nil, http.StatusBadRequest
	}
	if !s.Authorize(ctx, platform, owner, repo) {
		return nil, http.StatusForbidden
	}
	if s.Store == nil {
		return &argus.ConsoleAskClearResponse{Cleared: false, Message: "存储未装配"}, http.StatusServiceUnavailable
	}
	user, _, _ := SessionFromContext(ctx)
	key := qa.ConsoleSessionKey(user, platform, owner, repo, number)
	if err := s.qa().ClearSession(ctx, key); err != nil {
		s.log().Error("argus.ask.clear_session_failed", "key", key, "error", err.Error())
		return &argus.ConsoleAskClearResponse{Cleared: false, Message: "清空会话失败，请稍后重试"}, http.StatusInternalServerError
	}
	return &argus.ConsoleAskClearResponse{Cleared: true, Message: "ok"}, http.StatusOK
}
