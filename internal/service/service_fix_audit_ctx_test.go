// service_fix_audit_ctx_test.go —— #325 修复 ctx 超时后失败审计仍须落库。
package service

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/oagentkit/tools/workcopy"
	"github.com/oekit/logx"
	"github.com/yi-nology/go-git-platform/provider"

	"github.com/yi-nology/argus/internal/argusctx"
	"github.com/yi-nology/argus/internal/config"
	"github.com/yi-nology/argus/internal/storage"
)

// TestServiceFixFindingAuditPersistsWhenFixCtxExpired：MCP 修复路径——修复 ctx
// 因硬超时失效后，失败审计（finding.fix_done, ok=false）仍须落 control_plane_audits。
func TestServiceFixFindingAuditPersistsWhenFixCtxExpired(t *testing.T) {
	store, err := storage.Open(filepath.Join(t.TempDir(), "fix-audit-mcp.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	svc := &Service{
		Store: store,
		Cfg:   &config.Config{FixAgent: "noop", FixTimeout: time.Nanosecond},
		WC:    workcopy.NewPool(t.TempDir(), logx.Nop()),
		Log:   logx.Nop(),
	}
	ctx := ContextWithScope(context.Background(), "admin")
	if _, err := serviceFixFinding(svc, ctx, "gitea", "acme", "app", "1", "abcdef12"); err == nil {
		t.Fatal("前置失败：超时路径应返回错误")
	}
	rows, err := store.ListControlPlaneAudits(context.Background(), storage.ControlPlaneAuditFilter{
		Action: string(auditFindingFixDone), Limit: 20,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if strings.Contains(row.Detail, "abcdef12") && strings.Contains(row.Detail, "\"channel\":\"mcp\"") {
			return
		}
	}
	t.Fatalf("超时失败审计应落库（finding.fix_done/mcp），实得 %d 行: %+v", len(rows), rows)
}

// TestRunFixReplyAuditPersistsWhenFixCtxExpired：评论修复路径（runFixReply）同型。
func TestRunFixReplyAuditPersistsWhenFixCtxExpired(t *testing.T) {
	store, err := storage.Open(filepath.Join(t.TempDir(), "fix-audit-comment.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	plat := &commentGateProvider{}
	sdk := argusctx.NewSDKCtxStubbed(logx.Nop(), map[string]provider.Provider{"gitea": plat})
	svc := &Service{
		Store: store,
		SDK:   sdk,
		Cfg:   &config.Config{FixAgent: "noop", FixTimeout: time.Nanosecond},
		WC:    workcopy.NewPool(t.TempDir(), logx.Nop()),
		Log:   logx.Nop(),
	}
	svc.runFixReply("key-audit", "gitea", "acme", "app", "1", "abcdef12", "deliv-1")

	rows, err := store.ListControlPlaneAudits(context.Background(), storage.ControlPlaneAuditFilter{
		Action: string(auditFindingFixDone), Limit: 20,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if strings.Contains(row.Detail, "abcdef12") && strings.Contains(row.Detail, "\"ok\":false") {
			return
		}
	}
	t.Fatalf("评论修复超时失败审计应落库（finding.fix_done ok=false），实得 %d 行: %+v", len(rows), rows)
}
