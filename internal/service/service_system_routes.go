// service_system_routes.go —— 系统信息 + 合并人工决策依据读面（v9.11.0）。
// 两面都是只读运维/决策材料：
//   - GET /system/info                前后端版本口径 + 占用空间 + 依赖健康
//   - GET /console/merge-decision-basis 评论/回复/意见处置聚合（人类辅助合并决策）
//
// 鉴权：Bearer（与 /console/* 同档）——占用与意见清单不给匿名。
// 查询绑定走 oekit validatorh（与 biz/handler bind 同源），不再手写 c.Query 串。
package service

import (
	"context"
	"net/http"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/oekit/hertz/validatorh"
	mw "github.com/oekit/middleware"
)

// RegisterSystemRoutes 挂系统信息与合并决策依据读面。
//
// 接线（main.go registerCustom）：
//
//	service.RegisterSystemRoutes(h, svc)
//
// 路径约定：decision-basis 走 /console/merge-decision-basis（不挂 /merges/*，
// 避免与 IDL 生成的 /merges/:opId 参数路由冲突——:opId 会把 "decision-basis"
// 吃成操作 ID）。
func RegisterSystemRoutes(h *server.Hertz, s *Service) {
	if h == nil || s == nil {
		return
	}
	auth := s.BearerMiddleware()
	h.GET("/system/info", auth, systemInfoHandler(s))
	h.GET("/console/merge-decision-basis", auth, mergeDecisionBasisHandler(s))
	// 兼容别名（前端过渡期）；同样受 :opId 限制，仅作显式注册兜底。
	h.GET("/merges/decision-basis", auth, mergeDecisionBasisHandler(s))
}

// mergeBasisQuery 决策依据查询参数（validatorh 绑定；字段名对齐 query）。
type mergeBasisQuery struct {
	Platform string `query:"platform" vd:"required"`
	Owner    string `query:"owner" vd:"required"`
	Repo     string `query:"repo" vd:"required"`
	Number   string `query:"number" vd:"required"`
}

func systemInfoHandler(s *Service) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		data, status := s.SystemInfo(ctx)
		if status != http.StatusOK {
			failJSON(c, status, data, "系统信息读取失败")
			return
		}
		mw.SuccessResp(c, data)
	}
}

func mergeDecisionBasisHandler(s *Service) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		var q mergeBasisQuery
		if err := validatorh.BindAndValidate(c, &q); err != nil {
			mw.ErrorResp(c, http.StatusBadRequest, "需要 platform/owner/repo/number 参数")
			return
		}
		data, status := s.MergeDecisionBasis(ctx,
			strings.TrimSpace(q.Platform), strings.TrimSpace(q.Owner),
			strings.TrimSpace(q.Repo), strings.TrimSpace(q.Number))
		if status != http.StatusOK {
			failJSON(c, status, data, "决策依据读取失败")
			return
		}
		mw.SuccessResp(c, data)
	}
}

// failJSON 统一失败信封：data 里有 error 键则透出，否则用 fallback 文案。
func failJSON(c *app.RequestContext, status int, data map[string]any, fallback string) {
	if msg, ok := data["error"].(string); ok && msg != "" {
		mw.ErrorResp(c, status, msg)
		return
	}
	mw.ErrorResp(c, status, fallback)
}
