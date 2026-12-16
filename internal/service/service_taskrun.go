// service_taskrun.go —— #14 Run/Attempt/Session 统一观测读面（手挂路由，
// 与 /learnings 同范式）：GET /tasks/:taskId/run。
//
// 聚合四路事实（零 LLM、纯 DB）：任务身份（attempt/trace/状态）→ 冻结计划
// （ReviewPlanSnapshot：workflow/bot/profile 版本）→ 步骤/委派画像 → 用量
// （usage_events 按 attempt 聚合）。可见性与 /tasks/:taskId/stages 同语义：
// 域外任务按不存在处理（不泄露存在性）。
package service

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/oekit/middleware"

	"github.com/yi-nology/argus/internal/plugin"
	"github.com/yi-nology/argus/internal/storage"
)

// RegisterTaskRunRoutes 统一观测读面路由注册（main.go registerCustom 接线）。
func RegisterTaskRunRoutes(h *server.Hertz, s *Service) {
	auth := s.BearerMiddleware()
	h.GET("/tasks/:taskId/run", auth, taskRunHandler(s))
}

func taskRunHandler(s *Service) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		data, ok := s.GetTaskRun(ctx, c.Param("taskId"))
		if !ok {
			mw.ErrorResp(c, http.StatusNotFound, "任务不存在或不可见")
			return
		}
		mw.SuccessRespMsg(c, data, "ok")
	}
}

// GetTaskRun 组装任务级 Run/Attempt 观测视图；ok=false = 不存在/域外。
func (s *Service) GetTaskRun(ctx context.Context, taskID string) (map[string]any, bool) {
	return getTaskRunSvc(s, ctx, taskID)
}

// getTaskRunSvc 包级实现（Service 实质方法数受 archcheck 阈值约束）。
func getTaskRunSvc(s *Service, ctx context.Context, taskID string) (map[string]any, bool) {
	task, err := s.Store.GetTask(ctx, taskID)
	if err != nil {
		return nil, false
	}
	if !s.taskVisible(ctx, task.Platform, task.Owner, task.Repo) {
		return nil, false // 域外任务按不存在处理（不泄露存在性）
	}
	arts := storage.DecodeJSONMap(task.ArtifactsJSON)

	out := map[string]any{
		"task_id":     task.ID,
		"kind":        task.Kind,
		"status":      task.Status,
		"verdict":     task.Verdict,
		"tokens_used": task.TokensUsed,
		"head_sha":    task.HeadSHA,
		"trace_id":    task.TraceID,
	}

	if !task.CreatedAt.IsZero() {
		out["created_at"] = task.CreatedAt.Unix()
	}
	if !task.UpdatedAt.IsZero() {
		out["updated_at"] = task.UpdatedAt.Unix()
	}

	// —— Run/Attempt 身份（usage_events 的 AttemptID 为准；artifact 兜底）——
	attempts, usage, events := taskRunUsage(s, ctx, taskID)
	out["attempts"] = attempts
	out["usage"] = usage
	if len(attempts) > 0 {
		out["attempt_id"] = attempts[len(attempts)-1]
	} else if v := strings.TrimSpace(arts[plugin.ArtifactAttemptID]); v != "" {
		out["attempt_id"] = v
	}
	// 瀑布图时间轴数据面（#226 Layer 3）：attempt 起止跨度 + 逐调用事件（最多末 200 条）。
	if spans, calls, total := taskRunTimeline(events); len(spans) > 0 {
		out["attempt_spans"] = spans
		if len(calls) > 0 {
			out["call_events"] = calls
		}
		if total > len(calls) {
			out["call_events_total"] = total
		}
	}

	// —— 冻结计划（ReviewPlanSnapshot：workflow/bot/profile 版本口径）——
	if raw := strings.TrimSpace(arts[plugin.ArtifactReviewPlanSnapshot]); raw != "" {
		var plan any
		if json.Unmarshal([]byte(raw), &plan) == nil {
			out["plan_snapshot"] = plan
		}
	}
	// 工作流步骤执行摘要（V13-a 结果面；#226 Layer 3：步骤状态/耗时/成本/起止时间）。
	if wf := taskRunWorkflow(task.ResultJSON); wf != nil {
		out["workflow"] = wf
	}
	// —— 编排/委派画像（任务级摘要）——
	for key, outKey := range map[string]string{
		plugin.ArtifactWorkflowSlug:    "workflow_slug",
		plugin.ArtifactWorkflowVersion: "workflow_version",
		plugin.ArtifactWorkflowSummary: "workflow_summary",
		plugin.ArtifactDelegatedMode:   "delegated_mode",
		plugin.ArtifactHarnessUsage:    "harness_usage",
	} {
		if v := strings.TrimSpace(arts[key]); v != "" {
			if outKey == "harness_usage" {
				var usage any
				if json.Unmarshal([]byte(v), &usage) == nil {
					out[outKey] = usage
				}
				continue
			}
			out[outKey] = v
		}
	}
	// —— 执行画像引用（Bot 级）——
	if p := strings.TrimSpace(arts["harness_profile"]); p != "" {
		out["harness_profile"] = p
	}
	return out, true
}

// taskRunWorkflow 从 result_json 透出工作流执行摘要（无/坏 JSON 返回 nil）。
func taskRunWorkflow(resultJSON string) *plugin.WorkflowRunSummary {
	if strings.TrimSpace(resultJSON) == "" {
		return nil
	}
	var payload struct {
		Workflow *plugin.WorkflowRunSummary `json:"workflow"`
	}
	if json.Unmarshal([]byte(resultJSON), &payload) != nil {
		return nil
	}
	return payload.Workflow
}

// taskRunUsage usage_events 聚合：attempts 保序去重（首现序，末位=最新），
// usage 为总量与调用数（按事件落账口径，不含预算预估）；事件原样返回供时间轴抽取。
func taskRunUsage(s *Service, ctx context.Context, taskID string) ([]string, map[string]any, []storage.UsageEvent) {
	events, err := s.Store.TaskUsageEvents(ctx, taskID)
	if err != nil {
		return nil, map[string]any{"calls": 0}, nil
	}
	seen := map[string]bool{}
	attempts := make([]string, 0, 2)
	calls := 0
	var input, output, cached int
	var cost float64
	for i := range events {
		ev := &events[i]
		calls++
		input += ev.InputTokens
		output += ev.OutputTokens
		cached += ev.CachedTokens
		cost += ev.EstimatedCost
		if a := strings.TrimSpace(ev.AttemptID); a != "" && !seen[a] {
			seen[a] = true
			attempts = append(attempts, a)
		}
	}
	return attempts, map[string]any{
		"calls":    calls,
		"input":    input,
		"output":   output,
		"cached":   cached,
		"cost_usd": cost,
	}, events
}

// taskRunTimeline 从逐调用事件抽取瀑布图数据面：attempt 起止跨度（按首现序）
// 与末 200 条调用事件（带时间、模型、token、成本）。
func taskRunTimeline(events []storage.UsageEvent) (spans []map[string]any, calls []map[string]any, total int) {
	if len(events) == 0 {
		return nil, nil, 0
	}
	type agg struct {
		id                          string
		firstMS, lastMS             int64
		calls, input, output, cache int
		cost                        float64
	}
	order := make([]*agg, 0, 2)
	byID := map[string]*agg{}
	for i := range events {
		ev := &events[i]
		id := strings.TrimSpace(ev.AttemptID)
		at := ev.OccurredAt.UnixMilli()
		a := byID[id]
		if a == nil {
			a = &agg{id: id, firstMS: at, lastMS: at}
			byID[id] = a
			order = append(order, a)
		}
		if at < a.firstMS {
			a.firstMS = at
		}
		if at > a.lastMS {
			a.lastMS = at
		}
		a.calls++
		a.input += ev.InputTokens
		a.output += ev.OutputTokens
		a.cache += ev.CachedTokens
		a.cost += ev.EstimatedCost
	}
	spans = make([]map[string]any, 0, len(order))
	for _, a := range order {
		spans = append(spans, map[string]any{
			"attempt_id":    a.id,
			"started_at_ms": a.firstMS,
			"ended_at_ms":   a.lastMS,
			"calls":         a.calls,
			"input":         a.input,
			"output":        a.output,
			"cached":        a.cache,
			"cost_usd":      a.cost,
		})
	}
	total = len(events)
	const maxCalls = 200
	start := 0
	if total > maxCalls {
		start = total - maxCalls
	}
	calls = make([]map[string]any, 0, total-start)
	for i := start; i < total; i++ {
		ev := &events[i]
		calls = append(calls, map[string]any{
			"at_ms":      ev.OccurredAt.UnixMilli(),
			"attempt_id": strings.TrimSpace(ev.AttemptID),
			"provider":   ev.Provider,
			"model":      ev.Model,
			"input":      ev.InputTokens,
			"output":     ev.OutputTokens,
			"cached":     ev.CachedTokens,
			"cost_usd":   ev.EstimatedCost,
		})
	}
	return spans, calls, total
}
