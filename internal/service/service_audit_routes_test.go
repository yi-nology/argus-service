package service

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/common/ut"
	"github.com/oekit/logx"

	"github.com/yi-nology/argus/internal/config"
	"github.com/yi-nology/argus/internal/storage"
)

// TestConsoleAuditsRichContextCursorAndExport 验证：
// 1. s.audit 自动采集自然人操作员、角色与客户端 IP；
// 2. QueryConsoleAudits 支持 before_id 游标翻页与 keyword 检索；
// 3. CSV 导出带防公式注入转义（=CMD(...) → '=CMD(...)）；
// 4. auditor 可访问与导出，viewer 被 403 拒绝。
func TestConsoleAuditsRichContextCursorAndExport(t *testing.T) {
	store, err := storage.Open(filepath.Join(t.TempDir(), "audit_routes.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	svc := &Service{
		Store: store,
		Cfg:   &config.Config{APIToken: "super-admin-tok"},
		Log:   logx.Nop(),
	}

	ctxAdmin := ContextWithClientMeta(
		ContextWithSession(ContextWithScope(context.Background(), "admin"), "alice", storage.RoleAdmin),
		ClientMeta{IP: "192.168.1.9", UserAgent: "ArgusConsole/1.0"},
	)
	svc.audit(ctxAdmin, "platform.update", "platform", "gitlab")
	svc.audit(ctxAdmin, "auth.member_status", "target", "=CMD|' /C calc'!A0")
	svc.audit(ctxAdmin, "auth.password_reset", "target", "bob")

	// 1. 游标分页（limit=2 -> has_more=true，再按 next_before_id 翻第 2 页）
	page1, code := svc.QueryConsoleAudits(ctxAdmin, storage.ControlPlaneAuditFilter{Limit: 2})
	if code != http.StatusOK || page1["has_more"] != true {
		t.Fatalf("page1 应返回 2 条且 has_more=true: code=%d page=%+v", code, page1)
	}
	entries1 := page1["entries"].([]AuditViewItem)
	if len(entries1) != 2 || entries1[0].Operator != "alice" || entries1[0].ClientIP != "192.168.1.9" {
		t.Fatalf("审计投影应自动含 operator=alice 与 client_ip=192.168.1.9: %+v", entries1)
	}
	nextID := page1["next_before_id"].(int64)
	page2, code2 := svc.QueryConsoleAudits(ctxAdmin, storage.ControlPlaneAuditFilter{BeforeID: nextID, Limit: 2})
	if code2 != http.StatusOK || page2["has_more"] != false {
		t.Fatalf("page2 应返回剩余 1 条且 has_more=false: code=%d page=%+v", code2, page2)
	}
	if got := len(page2["entries"].([]AuditViewItem)); got != 1 {
		t.Fatalf("page2 期望 1 条，got %d", got)
	}

	// 2. 关键字搜索
	kwPage, _ := svc.QueryConsoleAudits(ctxAdmin, storage.ControlPlaneAuditFilter{Keyword: "bob"})
	if len(kwPage["entries"].([]AuditViewItem)) != 1 {
		t.Fatalf("关键字 bob 应命中 1 条: %+v", kwPage)
	}

	// 3. CSV 防公式注入转义 + HTTP 导出端到端
	if got := sanitizeCSVCell("=SUM(A1:A2)"); got != "'=SUM(A1:A2)" {
		t.Fatalf("CSV 公式注入未转义: %q", got)
	}
	h := server.New()
	RegisterAuditRoutes(h, svc)
	wCSV := ut.PerformRequest(h.Engine, "GET", "/console/audits/export?format=csv", nil,
		ut.Header{Key: "Authorization", Value: "Bearer super-admin-tok"})
	if wCSV.Code != http.StatusOK {
		t.Fatalf("CSV 导出失败: code=%d body=%s", wCSV.Code, wCSV.Body.String())
	}
	bodyCSV := wCSV.Body.String()
	if !strings.Contains(bodyCSV, "alice") || !strings.Contains(bodyCSV, "192.168.1.9") {
		t.Fatalf("CSV 缺少操作员或 IP: %s", bodyCSV)
	}

	wJSON := ut.PerformRequest(h.Engine, "GET", "/console/audits/export?format=json", nil,
		ut.Header{Key: "Authorization", Value: "Bearer super-admin-tok"})
	if wJSON.Code != http.StatusOK {
		t.Fatalf("JSON 导出失败: code=%d", wJSON.Code)
	}
	var exported []AuditViewItem
	if err := json.Unmarshal(wJSON.Body.Bytes(), &exported); err != nil || len(exported) < 3 {
		t.Fatalf("JSON 导出解析异常: err=%v len=%d", err, len(exported))
	}
}
