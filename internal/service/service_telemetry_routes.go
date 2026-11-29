// service_telemetry_routes.go —— D8 客户端错误遥测（gap §4 D8）：浏览器
// window.error / unhandledrejection / ErrorBoundary → POST /telemetry/client。
// 手挂路由（/healthz /metrics 与 G5 learnings 同形态，registerCustom 接线）。
//
// 设计取舍：
//   - 免鉴权：白屏与登录前故障最有价值，挂 Bearer 会把恰恰最需要的样本挡在
//     401 外；本面无仓库数据，滥用面=日志噪声——载荷上限 + 字段脱敏 + 全局限流
//     （ARGUS_API_RATE_RPM）兜底。
//   - 不落库：只结构化留痕（argus.client_error）+ 计数指标
//     argus_client_errors_total{kind}。先让白屏可 grep、可告警；聚合分析等
//     有真实量与查询需求再考虑存储面。
package service

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"
	mw "github.com/oekit/middleware"

	"github.com/yi-nology/argus/internal/obs"
)

// 遥测载荷上限与字段钳制：免鉴权面不收无界输入，栈/消息截断后留痕。
const (
	telemetryBodyMax  = 16 << 10 // 请求体上限 16KB
	telemetryMsgMax   = 2048
	telemetryStackMax = 8192
	telemetryURIMax   = 512
)

// telemetryKinds 白名单：未知 kind 归 "other"（不放行任意标签值进指标）。
var telemetryKinds = map[string]string{
	"error":              "error",
	"unhandledrejection": "unhandledrejection",
	"boundary":           "boundary",
	"resource":           "resource",
}

// RegisterTelemetryRoutes D8 客户端错误遥测路由注册。
//
// 接线（main.go registerCustom 内，紧跟 learnings/webhook 手挂路由之后）：
//
//	service.RegisterTelemetryRoutes(h, svc)
//
// 鉴权：公开面（security: []，与 /healthz 同级）——理由见文件头。
func RegisterTelemetryRoutes(h *server.Hertz, s *Service) {
	h.POST("/telemetry/client", clientTelemetryHandler(s))
}

type clientTelemetryReq struct {
	Kind    string `json:"kind"`
	Message string `json:"message"`
	Stack   string `json:"stack"`
	URL     string `json:"url"`
}

// clientTelemetryHandler POST /telemetry/client：收一条客户端错误样本。
// 任何输入错误都只回 400 信封、不回显细节；成功回 204 语义（信封 200 + 空 data）。
func clientTelemetryHandler(s *Service) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		raw := c.Request.Body()
		if len(raw) > telemetryBodyMax {
			mw.ErrorResp(c, http.StatusRequestEntityTooLarge, "载荷过大")
			return
		}
		var req clientTelemetryReq
		if err := json.Unmarshal(raw, &req); err != nil {
			mw.ErrorResp(c, http.StatusBadRequest, "非法 JSON")
			return
		}
		kind := telemetryKinds[strings.TrimSpace(req.Kind)]
		if kind == "" {
			kind = "other"
		}
		obs.IncrClientError(ctx, kind)
		// 字段钳制 + 控制字符剥离：免鉴权日志面不收无界/不可读载荷。
		s.Log.Warn("argus.client_error",
			"kind", kind,
			"message", sanitizeTelemetryText(req.Message, telemetryMsgMax),
			"url", sanitizeTelemetryText(req.URL, telemetryURIMax),
			"stack", sanitizeTelemetryText(req.Stack, telemetryStackMax),
		)
		mw.SuccessRespMsg(c, nil, "ok")
	}
}

// sanitizeTelemetryText 剥控制字符（保留 \n\t）+ 按 rune 数截断 + 非法 UTF-8 清洗。
func sanitizeTelemetryText(v string, max int) string {
	v = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return r
		}
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, v)
	if !utf8.ValidString(v) {
		v = strings.ToValidUTF8(v, "")
	}
	if n := utf8.RuneCountInString(v); n > max {
		r := []rune(v)
		v = string(r[:max]) + "…"
	}
	return v
}
