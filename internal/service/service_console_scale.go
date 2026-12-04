// service_console_scale.go —— 控制台规模化能力路由：
//   - GET  /console/tasks                   真服务端分页（返回 tasks + total + limit + offset）
//   - POST /console/findings/batch-suppress 批量抑制误报（单批 ≤ 100 条）
//   - POST /console/fix-approvals/batch-decide 批量裁决高危修复审批单（单批 ≤ 50 张）
package service

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"
	mw "github.com/oekit/middleware"

	argus "github.com/yi-nology/argus/biz/model/argus"
	"github.com/yi-nology/argus/internal/storage"
)

const (
	maxBatchSuppress = 100
	maxBatchDecide   = 50
)

// RegisterConsoleScaleRoutes 注册真分页任务与批量处置路由（均挂 BearerMiddleware）。
func RegisterConsoleScaleRoutes(h *server.Hertz, s *Service) {
	if h == nil || s == nil {
		return
	}
	auth := s.BearerMiddleware()
	h.GET("/console/tasks", auth, consoleTasksPagedHandler(s))
	h.POST("/console/findings/batch-suppress", auth, consoleBatchSuppressHandler(s))
	h.POST("/console/fix-approvals/batch-decide", auth, consoleBatchDecideHandler(s))
}

func consoleTasksPagedHandler(s *Service) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		if s.Store == nil {
			mw.ErrorResp(c, http.StatusServiceUnavailable, "存储未装配")
			return
		}
		limit, _ := strconv.Atoi(strings.TrimSpace(c.Query("limit")))
		if limit <= 0 {
			limit = 20
		}
		if limit > 100 {
			limit = 100
		}
		offset, _ := strconv.Atoi(strings.TrimSpace(c.Query("offset")))
		if offset < 0 {
			offset = 0
		}
		f := storage.TaskListFilter{
			Status:   strings.TrimSpace(c.Query("status")),
			Platform: strings.TrimSpace(c.Query("platform")),
			Owner:    strings.TrimSpace(c.Query("owner")),
			Repo:     strings.TrimSpace(c.Query("repo")),
			Kind:     strings.TrimSpace(c.Query("kind")),
			Q:        strings.TrimSpace(c.Query("q")),
			Limit:    limit,
			Offset:   offset,
		}
		var pats []storage.RepoPattern
		var fallbackPostFilter bool
		if tp := TokenReposFromContext(ctx); tp != "" {
			if translated, ok := translateRepoPatterns(tp); ok {
				pats = translated
			} else {
				fallbackPostFilter = true
			}
		}
		rows, total, err := s.Store.ListTasksPaged(ctx, f, pats)
		if err != nil {
			s.log().Error("argus.console.tasks_paged_failed", "error", err.Error())
			mw.ErrorResp(c, http.StatusInternalServerError, "查询任务列表失败")
			return
		}
		if fallbackPostFilter {
			filtered := rows[:0]
			for _, r := range rows {
				if s.AuthorizeTask(ctx, r.Platform, r.Owner, r.Repo) {
					filtered = append(filtered, r)
				}
			}
			rows = filtered
			total = int64(len(rows))
		}
		items := make([]map[string]any, 0, len(rows))
		for _, r := range rows {
			items = append(items, map[string]any{
				"id":             r.ID,
				"task_id":        r.ID,
				"kind":           r.Kind,
				"platform":       r.Platform,
				"owner":          r.Owner,
				"repo":           r.Repo,
				"number":         r.Number,
				"head_sha":       r.HeadSHA,
				"status":         r.Status,
				"verdict":        r.Verdict,
				"fix_status":     r.FixStatus,
				"tokens_used":    r.TokensUsed,
				"reply_state":    r.ReplyState,
				"fail_reason":    r.FailReason,
				"silenced_floor": r.SilencedFloor,
				"silenced_cap":   r.SilencedCap,
				"created_at":     r.CreatedAt.Unix(),
				"updated_at":     r.UpdatedAt.Unix(),
			})
		}
		c.JSON(http.StatusOK, map[string]any{
			"tasks":  items,
			"total":  total,
			"limit":  limit,
			"offset": offset,
		})
	}
}

type batchSuppressItem struct {
	Platform    string `json:"platform"`
	Owner       string `json:"owner"`
	Repo        string `json:"repo"`
	Number      string `json:"number"`
	Fingerprint string `json:"fingerprint"`
	Comment     string `json:"comment"`
}

func consoleBatchSuppressHandler(s *Service) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		if ScopeFromContext(ctx) != "admin" {
			mw.ErrorResp(c, http.StatusForbidden, "批量抑制需要管理员权限")
			return
		}
		var body struct {
			Items []batchSuppressItem `json:"items"`
		}
		if err := json.Unmarshal(c.Request.Body(), &body); err != nil {
			mw.ErrorResp(c, http.StatusBadRequest, "请求体 JSON 格式错误")
			return
		}
		if len(body.Items) == 0 || len(body.Items) > maxBatchSuppress {
			mw.ErrorResp(c, http.StatusBadRequest, "单次批量抑制条数须在 1 到 100 之间")
			return
		}
		matched, skipped := 0, 0
		for _, it := range body.Items {
			fp := strings.TrimSpace(it.Fingerprint)
			comment := strings.TrimSpace(it.Comment)
			req := &argus.SuppressFindingRequest{
				Platform:    strings.TrimSpace(it.Platform),
				Owner:       strings.TrimSpace(it.Owner),
				Repo:        strings.TrimSpace(it.Repo),
				Number:      strings.TrimSpace(it.Number),
				Fingerprint: strPtr(fp),
				Comment:     strPtr(comment),
			}
			resp, status := s.SuppressFinding(ctx, req)
			if status == http.StatusOK && resp != nil && resp.Matched {
				matched++
			} else {
				skipped++
			}
		}
		s.audit(ctx, "finding.batch_suppress", "total", len(body.Items), "matched", matched, "skipped", skipped)
		c.JSON(http.StatusOK, map[string]any{
			"total":   len(body.Items),
			"matched": matched,
			"skipped": skipped,
		})
	}
}

func consoleBatchDecideHandler(s *Service) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		if !canDecide(ctx) {
			mw.ErrorResp(c, http.StatusForbidden, "仅业务审批人（maintainer）或部署超管可批量裁决审批单")
			return
		}
		var body struct {
			IDs      []string `json:"ids"`
			Decision string   `json:"decision"`
			Reason   string   `json:"reason"`
		}
		if err := json.Unmarshal(c.Request.Body(), &body); err != nil {
			mw.ErrorResp(c, http.StatusBadRequest, "请求体 JSON 格式错误")
			return
		}
		if len(body.IDs) == 0 || len(body.IDs) > maxBatchDecide {
			mw.ErrorResp(c, http.StatusBadRequest, "单次批量裁决条数须在 1 到 50 之间")
			return
		}
		dec := strings.TrimSpace(body.Decision)
		if dec != storage.FixApprovalApproved && dec != storage.FixApprovalRejected {
			mw.ErrorResp(c, http.StatusBadRequest, "decision 须为 approved 或 rejected")
			return
		}
		reason := strings.TrimSpace(body.Reason)
		if reason == "" {
			if dec == storage.FixApprovalApproved {
				reason = "工作台批量批准"
			} else {
				reason = "工作台批量拒绝"
			}
		}
		decided, skipped := 0, 0
		for _, id := range body.IDs {
			_, status := s.DecideFixApproval(ctx, &argus.FixApprovalDecideRequest{
				ID:       strings.TrimSpace(id),
				Decision: dec,
				Reason:   strPtr(reason),
			})
			if status == http.StatusOK {
				decided++
			} else {
				skipped++
			}
		}
		s.audit(ctx, "fixapproval.batch_decide", "decision", dec, "total", len(body.IDs), "decided", decided, "skipped", skipped)
		c.JSON(http.StatusOK, map[string]any{
			"total":   len(body.IDs),
			"decided": decided,
			"skipped": skipped,
		})
	}
}
