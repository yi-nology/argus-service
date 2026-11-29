// service_learns_routes.go —— G5 学习环透明面路由注册（导出给 main.go
// registerCustom 接线）+ 手挂路由的授权门矩阵。
//
// 为什么手挂而不进 idl/argus.thrift：learnings 是 G5 透明面（读侧/审批），
// IDL 是既有 18 个 service 块的契约面（idl/** 非本面归属）；与 /healthz
// /metrics 同形态走 registerCustom 侧注册。对外契约产物是 docs/api/openapi.yaml
// （scripts/openapi-gen 的 custom 段收录本组路由）。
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

// learningsAuthz G5 路由授权门矩阵（routeAuthzMatrix 同形态，独立清单）。
// 不并入 routeAuthzMatrix 的原因：那是 IDL 路由防漂移单源，
// TestAuthzMatrixCoversIDL 对「不在 IDL 清单的非 exempt 行」判死行红——
// 手挂路由（/healthz /metrics 与本组）不入该矩阵，授权执行在各 handler 内。
var learningsAuthz = []RouteAuthzRow{
	{"GET", "/learnings", AuthzGateRowFilter, "清单行过滤 AuthorizeRowFilter（read_repository 档；G5）"},
	{"GET", "/learnings/:key", AuthzGateRepo, "明细：请求仓坐标方法内 Authorize（G5）"},
	{"POST", "/learnings/:key/review", AuthzGateRepo, "审批：admin 裁定面（canDecide）+ 方法内 Authorize（G5）"},
}

// LearningsAuthzMatrix 只读导出（e2e 门禁/文档对账用，与 AuthzMatrix 同形）。
func LearningsAuthzMatrix() []RouteAuthzRow { return learningsAuthz }

// RegisterLearningsRoutes G5 学习环透明面路由注册。
//
// 接线（main.go registerCustom 内，紧跟其它手挂路由之后）：
//
//	service.RegisterLearningsRoutes(h, svc)
//
// 鉴权：三路由全挂 BearerMiddleware（scope 档位由 requiredScope 按 method+path
// 兜底 read/ci，仓库维度与审批档位在 handler 内二次判定——见 learningsAuthz
// 与 learningsReviewAdmin 的注释）。
func RegisterLearningsRoutes(h *server.Hertz, s *Service) {
	auth := s.BearerMiddleware()
	h.GET("/learnings", auth, learningsListHandler(s))
	h.GET("/learnings/:key", auth, learningsDetailHandler(s))
	h.POST("/learnings/:key/review", auth, learningsReviewHandler(s))
}

// learningsListHandler GET /learnings：query 过滤（platform/owner/repo/
// review_state/limit）。
func learningsListHandler(s *Service) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		limit, _ := strconv.Atoi(strings.TrimSpace(c.Query("limit")))
		data, status := s.ListLearnings(ctx, LearningsListRequest{
			Platform: c.Query("platform"), Owner: c.Query("owner"), Repo: c.Query("repo"),
			ReviewState: c.Query("review_state"), Limit: limit,
		})
		learningsReply(c, status, data)
	}
}

// learningsDetailHandler GET /learnings/:key：条目 + 溯源样本。
func learningsDetailHandler(s *Service) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		data, status := s.GetLearning(ctx, LearningDetailRequest{
			Key:      c.Param("key"),
			Platform: c.Query("platform"), Owner: c.Query("owner"), Repo: c.Query("repo"),
			Plugin: c.Query("plugin"),
		})
		learningsReply(c, status, data)
	}
}

// learningsReviewBody POST /learnings/:key/review 的 JSON body（G5 审批）。
type learningsReviewBody struct {
	State string `json:"state"`
	Note  string `json:"note"`
}

// learningsReviewHandler POST /learnings/:key/review：body {state, note?} +
// query 仓坐标。
func learningsReviewHandler(s *Service) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		var body learningsReviewBody
		if raw := c.Request.Body(); len(raw) > 0 {
			if err := json.Unmarshal(raw, &body); err != nil {
				learningsReply(c, http.StatusBadRequest, map[string]any{"error": "body 需为 JSON 对象 {state, note?}"})
				return
			}
		}
		data, status := s.ReviewLearning(ctx, LearningReviewRequest{
			Key:      c.Param("key"),
			Platform: c.Query("platform"), Owner: c.Query("owner"), Repo: c.Query("repo"),
			Plugin: c.Query("plugin"), State: body.State, Note: body.Note,
		})
		learningsReply(c, status, data)
	}
}

// learningsReply 响应壳（biz respond.go 的 reply 同语义；本面手挂路由不经
// biz/handler，故本地收敛）：200 → SuccessRespMsg；其余 → ErrorResp 并透出
// 服务层 map{"error"} 可操作原因（replyMsg/errDetail 同款）。
func learningsReply(c *app.RequestContext, status int, data any) {
	if status == http.StatusOK {
		mw.SuccessRespMsg(c, data, "ok")
		return
	}
	msg := "learnings 操作失败"
	if m, ok := data.(map[string]any); ok {
		if e, ok := m["error"].(string); ok && e != "" {
			msg = e
		}
	}
	mw.ErrorResp(c, status, msg)
}
