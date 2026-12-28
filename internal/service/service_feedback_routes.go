// service_feedback_routes.go —— V15 误报反馈闭环路由注册（手挂面，同 G5 学习环
// 同形态：不进 IDL 生成面，对外契约由 HandRouteList 授权矩阵 + e2e 契约测试钉住）。
//
//	POST   /feedback       提交/更新人工标注（admin + 仓库 Authorize + 审计）
//	GET    /feedback       清单查询（read 档；仓坐标 Authorize / 省略时行过滤）
//	DELETE /feedback/:id   删除（admin + 条目仓库 Authorize + 审计）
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
)

// RegisterFeedbackRoutes V15 误报反馈闭环手挂面。
func RegisterFeedbackRoutes(h *server.Hertz, s *Service) {
	auth := s.BearerMiddleware()
	h.POST("/feedback", auth, feedbackSubmitHandler(s))
	h.GET("/feedback", auth, feedbackListHandler(s))
	h.DELETE("/feedback/:id", auth, feedbackDeleteHandler(s))
}

// feedbackSubmitHandler POST /feedback：body FeedbackSubmitRequest。
func feedbackSubmitHandler(s *Service) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		var req FeedbackSubmitRequest
		if err := json.Unmarshal(c.Request.Body(), &req); err != nil {
			feedbackReply(c, http.StatusBadRequest, map[string]any{
				"error": "body 需为 JSON 对象 {platform,owner,repo,finding_fp,label,...}",
			})
			return
		}
		data, status := s.SubmitFindingFeedback(ctx, req)
		feedbackReply(c, status, data)
	}
}

// feedbackListHandler GET /feedback：query platform/owner/repo/label/bot/harness/limit。
func feedbackListHandler(s *Service) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		limit, _ := strconv.Atoi(strings.TrimSpace(c.Query("limit")))
		data, status := s.ListFindingFeedback(ctx, FeedbackListRequest{
			Platform: c.Query("platform"), Owner: c.Query("owner"), Repo: c.Query("repo"),
			Label: c.Query("label"), Bot: c.Query("bot"), Harness: c.Query("harness"), Limit: limit,
		})
		feedbackReply(c, status, data)
	}
}

// feedbackDeleteHandler DELETE /feedback/:id。
func feedbackDeleteHandler(s *Service) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		data, status := s.DeleteFindingFeedback(ctx, c.Param("id"))
		feedbackReply(c, status, data)
	}
}

// feedbackReply 响应壳（与 learningsReply 同语义：200 成功信封，其余透出可操作原因）。
func feedbackReply(c *app.RequestContext, status int, data any) {
	if status == http.StatusOK {
		mw.SuccessRespMsg(c, data, "ok")
		return
	}
	msg := "feedback 操作失败"
	if m, ok := data.(map[string]any); ok {
		if e, ok := m["error"].(string); ok && e != "" {
			msg = e
		}
	}
	mw.ErrorResp(c, status, msg)
}
