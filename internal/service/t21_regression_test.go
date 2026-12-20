package service

import (
	"context"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	oagentprogress "github.com/oagentkit/runtime/progress"
	"github.com/oekit/logx"

	"github.com/yi-nology/argus/internal/config"
	"github.com/yi-nology/argus/internal/progress"
	"github.com/yi-nology/argus/internal/storage"
	"github.com/yi-nology/argus/internal/tenant"
)

func TestMultiTenantEventsCarryTenant(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "sse_tenant.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	bus := oagentprogress.NewBus[progress.Event]()
	sub, cancel := bus.Subscribe(context.Background())
	defer cancel()

	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	s := &Service{Cfg: &config.Config{}, Store: st, Bus: bus, Log: logx.Nop()}
	s.StartOutboxFanout(ctx)

	task := storage.NewTask("code_review", "github", "acme", "app", "42")
	task.TenantID = "tenant-a"
	publishCreated(s, task)

	replyCtx := tenant.NewContext(context.Background(), "tenant-b")
	s.publishCommentReplied(replyCtx, "ok", "github", "acme", "app", "42")

	seen := map[string]string{}
	deadline := time.After(3 * time.Second)
	for len(seen) < 2 {
		select {
		case ev := <-sub:
			seen[ev.Type] = ev.Tenant
		case <-deadline:
			t.Fatalf("未收到预期 SSE 事件: seen=%v", seen)
		}
	}
	if seen[progress.EventTaskCreated] != "tenant-a" {
		t.Fatalf("task.created 缺租户: %q", seen[progress.EventTaskCreated])
	}
	if seen["comment.replied"] != "tenant-b" {
		t.Fatalf("comment.replied 缺租户: %q", seen["comment.replied"])
	}
}

func TestSessionAdminCannotTamperPeerAdmin(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "peer_admin.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	ctx := context.Background()
	if _, err := st.Auths().SeedBootstrapAdmin(ctx, "admin-root", "StrongPass123!"); err != nil {
		t.Fatal(err)
	}
	if err := st.Auths().CreateUser(ctx, &storage.User{
		Username: "admin-peer", PasswordHash: "x", Role: storage.RoleAdmin,
	}); err != nil {
		t.Fatal(err)
	}

	s := &Service{Cfg: &config.Config{}, Store: st, Log: logx.Nop()}
	sessAdminCtx := ContextWithSession(ctx, "admin-peer", storage.RoleAdmin)

	if _, status := s.SetMemberDisabled(sessAdminCtx, "admin-root", true); status != http.StatusForbidden {
		t.Fatalf("会话管理员停用同档 admin 应 403，got %d", status)
	}
	if _, status := s.ResetMemberPassword(sessAdminCtx, "admin-root", "NewStrongPass789!"); status != http.StatusForbidden {
		t.Fatalf("会话管理员重置同档 admin 密码应 403，got %d", status)
	}
	if _, status := s.RevokeMemberSessions(sessAdminCtx, "admin-root"); status != http.StatusForbidden {
		t.Fatalf("会话管理员强踢同档 admin 会话应 403，got %d", status)
	}

	// 静态部署超管（无会话）仍允许操作同档 admin。
	staticCtx := ContextWithScope(ctx, "admin")
	if _, status := s.RevokeMemberSessions(staticCtx, "admin-root"); status != http.StatusOK {
		t.Fatalf("静态部署超管操作 admin 应 200，got %d", status)
	}
}

func TestInboundWebhookBackfillsTaskIDAndReplayShortCircuits(t *testing.T) {
	st, err := storage.Open(filepath.Join(t.TempDir(), "wh_replay.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	ctx := context.Background()
	s := &Service{Cfg: &config.Config{}, Store: st, Log: logx.Nop()}
	recID := s.recordInbound(ctx, "gitea", "ev-1", "pull_request", `{"ok":true}`, "", true, "", "accepted", "", "")
	attachInboundTaskID(s, withInboundRecordID(ctx, recID), "t-live-1", "task_created")

	got, err := st.GetWebhookInboundPayload(ctx, recID)
	if err != nil || got == nil || got.TaskID != "t-live-1" {
		t.Fatalf("入站留痕应回填 task_id: got=%+v err=%v", got, err)
	}
	replayTaskID, dup, rerr := s.ReplayInboundPayload(ctx, recID)
	if rerr != nil || !dup || replayTaskID != "t-live-1" {
		t.Fatalf("已有 task_id 的入站载荷重放应短路: taskID=%q dup=%v err=%v", replayTaskID, dup, rerr)
	}
}
