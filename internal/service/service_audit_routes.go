// service_audit_routes.go —— 企业级审计日志查询（游标分页/关键字搜索/自然人投影）与合规导出（CSV/JSON）。
package service

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"
	mw "github.com/oekit/middleware"
	"github.com/oekit/pkg/pagination"

	"github.com/yi-nology/argus/internal/storage"
)

// AuditViewItem 控制台审计日志投影条目（从 detail JSON 自动提取自然人操作员/角色/来源 IP）。
type AuditViewItem struct {
	ID           int64  `json:"id"`
	Action       string `json:"action"`
	Tenant       string `json:"tenant"`
	Operator     string `json:"operator"`
	OperatorRole string `json:"operator_role,omitempty"`
	OperatorFP   string `json:"operator_fp,omitempty"`
	ClientIP     string `json:"client_ip,omitempty"`
	UserAgent    string `json:"user_agent,omitempty"`
	Detail       string `json:"detail"`
	CreatedAt    int64  `json:"created_at"`
}

// RegisterAuditRoutes 注册控制台审计日志查询与合规导出路由（均挂 BearerMiddleware + canReadAudit）。
func RegisterAuditRoutes(h *server.Hertz, s *Service) {
	if h == nil || s == nil {
		return
	}
	auth := s.BearerMiddleware()
	h.GET("/console/audits", auth, consoleAuditsListHandler(s))
	h.GET("/console/audits/export", auth, consoleAuditsExportHandler(s))
}

func parseAuditFilterFromQuery(c *app.RequestContext, forExport bool) storage.ControlPlaneAuditFilter {
	f := storage.ControlPlaneAuditFilter{
		Action:    strings.TrimSpace(c.Query("action")),
		Keyword:   strings.TrimSpace(c.Query("keyword")),
		ForExport: forExport,
	}
	if v, err := strconv.ParseInt(strings.TrimSpace(c.Query("since")), 10, 64); err == nil && v > 0 {
		f.Since = time.Unix(v, 0)
	}
	if v, err := strconv.ParseInt(strings.TrimSpace(c.Query("until")), 10, 64); err == nil && v > 0 {
		f.Until = time.Unix(v, 0)
	}
	if v, err := strconv.ParseInt(strings.TrimSpace(c.Query("before_id")), 10, 64); err == nil && v > 0 {
		f.BeforeID = v
	}
	if v, err := strconv.Atoi(strings.TrimSpace(c.Query("limit"))); err == nil && v > 0 {
		f.Limit = v
	}
	return f
}

func projectAuditRow(r storage.ControlPlaneAudit) AuditViewItem {
	item := AuditViewItem{
		ID:         r.ID,
		Action:     r.Action,
		Tenant:     r.TenantID,
		OperatorFP: r.OperatorFP,
		Detail:     r.Detail,
		CreatedAt:  r.CreatedAt.Unix(),
	}
	if r.Detail != "" {
		var kv map[string]any
		if json.Unmarshal([]byte(r.Detail), &kv) == nil {
			if v, ok := kv["operator"].(string); ok && v != "" {
				item.Operator = v
			} else if v, ok := kv["username"].(string); ok && v != "" {
				item.Operator = v
			}
			if v, ok := kv["operator_role"].(string); ok {
				item.OperatorRole = v
			}
			if v, ok := kv["client_ip"].(string); ok {
				item.ClientIP = v
			}
			if v, ok := kv["user_agent"].(string); ok {
				item.UserAgent = v
			}
		}
	}
	if item.Operator == "" && item.OperatorFP != "" {
		item.Operator = "fp:" + item.OperatorFP
	}
	return item
}

// QueryConsoleAudits 查询审计日志（支持游标分页与关键字过滤；admin / auditor / 超管可读）。
func (s *Service) QueryConsoleAudits(ctx context.Context, f storage.ControlPlaneAuditFilter) (map[string]any, int) {
	return queryConsoleAudits(s, ctx, f)
}

func queryConsoleAudits(s *Service, ctx context.Context, f storage.ControlPlaneAuditFilter) (map[string]any, int) {
	if !canReadAudit(ctx) {
		authzDeniedMetric(ctx, "/console/audits")
		return map[string]any{"error": "仅管理员或审计员可查看审计日志"}, http.StatusForbidden
	}
	if s.Store == nil {
		return nil, http.StatusServiceUnavailable
	}
	// 留 1 条探针位用于准确判定 has_more：缺省 50 / 上限 199 / 超限钳到上限。
	pageSize := pagination.Policy{DefaultPageSize: 50, MaxPageSize: 199}.NormalizeLimit(f.Limit)
	f.Limit = pageSize + 1
	rows, err := s.Store.ListControlPlaneAudits(ctx, f)
	if err != nil {
		s.log().Error("argus.audit.query_failed", "error", err.Error())
		return map[string]any{"error": "查询审计日志失败"}, http.StatusInternalServerError
	}
	hasMore := len(rows) > pageSize
	if hasMore {
		rows = rows[:pageSize]
	}
	items := make([]AuditViewItem, 0, len(rows))
	var nextBeforeID int64
	for _, r := range rows {
		items = append(items, projectAuditRow(r))
		nextBeforeID = r.ID
	}
	return map[string]any{
		"entries":        items,
		"has_more":       hasMore,
		"next_before_id": nextBeforeID,
	}, http.StatusOK
}

// sanitizeCSVCell 防止 Excel/Calc CSV 公式注入（以 = + - @ \t \r 开头时前置单引号）。
func sanitizeCSVCell(v string) string {
	if v == "" {
		return ""
	}
	switch v[0] {
	case '=', '+', '-', '@', '\t', '\r':
		return "'" + v
	default:
		return v
	}
}

func formatAuditsCSV(items []AuditViewItem) ([]byte, error) {
	var buf bytes.Buffer
	buf.Write([]byte{0xEF, 0xBB, 0xBF}) // UTF-8 BOM，保障中文 Excel 无乱码
	w := csv.NewWriter(&buf)
	if err := w.Write([]string{"id", "time_utc", "tenant", "action", "operator", "role", "client_ip", "operator_fp", "detail"}); err != nil {
		return nil, err
	}
	for _, it := range items {
		row := []string{
			strconv.FormatInt(it.ID, 10),
			time.Unix(it.CreatedAt, 0).UTC().Format(time.RFC3339),
			sanitizeCSVCell(it.Tenant),
			sanitizeCSVCell(it.Action),
			sanitizeCSVCell(it.Operator),
			sanitizeCSVCell(it.OperatorRole),
			sanitizeCSVCell(it.ClientIP),
			sanitizeCSVCell(it.OperatorFP),
			sanitizeCSVCell(it.Detail),
		}
		if err := w.Write(row); err != nil {
			return nil, err
		}
	}
	w.Flush()
	return buf.Bytes(), w.Error()
}

func consoleAuditsListHandler(s *Service) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		f := parseAuditFilterFromQuery(c, false)
		data, status := s.QueryConsoleAudits(ctx, f)
		respondJSON(c, data, status)
	}
}

func consoleAuditsExportHandler(s *Service) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		if !canReadAudit(ctx) {
			authzDeniedMetric(ctx, "/console/audits/export")
			mw.ErrorResp(c, http.StatusForbidden, "仅管理员或审计员可导出审计日志")
			return
		}
		if s.Store == nil {
			mw.ErrorResp(c, http.StatusServiceUnavailable, "存储未装配")
			return
		}
		format := strings.ToLower(strings.TrimSpace(c.Query("format")))
		if format == "" {
			format = "csv"
		}
		if format != "csv" && format != "json" {
			mw.ErrorResp(c, http.StatusBadRequest, "format 仅支持 csv 或 json")
			return
		}
		f := parseAuditFilterFromQuery(c, true)
		if f.Limit <= 0 {
			f.Limit = 2000
		}
		rows, err := s.Store.ListControlPlaneAudits(ctx, f)
		if err != nil {
			mw.ErrorResp(c, http.StatusInternalServerError, "导出审计日志失败")
			return
		}
		items := make([]AuditViewItem, 0, len(rows))
		for _, r := range rows {
			items = append(items, projectAuditRow(r))
		}
		s.audit(ctx, "audit.exported", "format", format, "count", len(items))
		stamp := time.Now().UTC().Format("20060102-150405")
		if format == "json" {
			c.Header("Content-Disposition", fmt.Sprintf(`attachment; filename="argus-audit-%s.json"`, stamp))
			c.Data(http.StatusOK, "application/json; charset=utf-8", mustMarshalJSON(items))
			return
		}
		payload, cerr := formatAuditsCSV(items)
		if cerr != nil {
			mw.ErrorResp(c, http.StatusInternalServerError, "生成 CSV 失败")
			return
		}
		c.Header("Content-Disposition", fmt.Sprintf(`attachment; filename="argus-audit-%s.csv"`, stamp))
		c.Data(http.StatusOK, "text/csv; charset=utf-8", payload)
	}
}

func mustMarshalJSON(v any) []byte {
	b, _ := json.MarshalIndent(v, "", "  ")
	return b
}
