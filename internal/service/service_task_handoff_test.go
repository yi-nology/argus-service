// service_task_handoff_test.go —— V14-b 主动接管（#346）服务面契约：
// 权限档（canDecide：admin 档 + 维护者/部署超管，平台管理角色不可裁定）、
// 跨仓拒绝（taskVisible）、审计落地（control_plane_audits + artifacts 三面同事实）、
// 状态码映射（404/409）。
package service

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	argus "github.com/yi-nology/argus/biz/model/argus"
	"github.com/yi-nology/argus/internal/storage"
)

func handoffTestSvc(t *testing.T) (*Service, *storage.Store, *storage.Task) {
	t.Helper()
	st, err := storage.Open(filepath.Join(t.TempDir(), "handoff-svc.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	st.RunnerID = "runner-a"
	ctx := context.Background()
	task := storage.NewTask("code_review", "gitea", "myorg", "app", "1")
	task.Status = storage.StatusPending
	if err := st.CreateTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	claimed, ok, err := st.ClaimNextPending(ctx)
	if err != nil || !ok {
		t.Fatalf("ClaimNextPending ok=%v err=%v", ok, err)
	}
	return &Service{Store: st, Log: testLogger{}}, st, claimed
}

// 权限档拒绝：read/ci 档 403；admin 角色会话（平台管理）不可裁定 403；
// 维护者会话与部署超管（admin 静态 token）可接管。
func TestHandoffTaskPermissionTiers(t *testing.T) {
	s, st, claimed := handoffTestSvc(t)
	denied := []struct {
		name string
		ctx  context.Context
	}{
		{"read 档", ContextWithScope(context.Background(), "read")},
		{"ci 档", ContextWithScope(context.Background(), "ci")},
		{"admin 角色会话（不可裁定）", ContextWithSession(ContextWithScope(context.Background(), "admin"), "alice", storage.RoleAdmin)},
	}
	for _, tc := range denied {
		if _, status := s.HandoffTask(tc.ctx, claimed.ID, "", ""); status != http.StatusForbidden {
			t.Fatalf("%s 应 403，got %d", tc.name, status)
		}
	}
	// 拒绝不得动租约/任务态。
	if held, err := st.ExecLeaseHeld(context.Background(), claimed.ID, "runner-a", 1); err != nil || !held {
		t.Fatalf("拒绝路径动了租约: held=%v err=%v", held, err)
	}
	if got, _ := st.GetTask(context.Background(), claimed.ID); got.Status != storage.StatusRunning {
		t.Fatalf("拒绝路径动了任务态: %s", got.Status)
	}

	// 维护者会话可裁定。
	maint := ContextWithSession(ContextWithScope(context.Background(), "admin"), "alice", storage.RoleMaintainer)
	resp, status := s.HandoffTask(maint, claimed.ID, "runner-b", "节点故障")
	if status != http.StatusOK {
		t.Fatalf("维护者接管应 200，got %d", status)
	}
	if resp.TaskId != claimed.ID || resp.Status != storage.StatusPending ||
		resp.HandoffFrom == nil || *resp.HandoffFrom != "runner-a" ||
		resp.HandoffTo == nil || *resp.HandoffTo != "runner-b" ||
		resp.Epoch == nil || *resp.Epoch != 2 {
		t.Fatalf("接管回执失真: %+v", resp)
	}
	// 部署超管（静态 token admin 档，无会话）同样可裁定。
	// 这里已回队（pending）→ 二次接管 409（状态映射）。
	if _, status := s.HandoffTask(adminCtx(), claimed.ID, "", ""); status != http.StatusConflict {
		t.Fatalf("二次接管应 409，got %d", status)
	}
}

// 审计落地：control_plane_audits 行 + 任务 artifacts（handoff_from/to/epoch）同事实。
func TestHandoffTaskAuditAndArtifacts(t *testing.T) {
	s, st, claimed := handoffTestSvc(t)
	ctx := adminCtx()
	if _, status := s.HandoffTask(ctx, claimed.ID, "runner-b", "节点故障"); status != http.StatusOK {
		t.Fatalf("接管应 200，got %d", status)
	}
	audits, err := st.ListControlPlaneAudits(context.Background(), storage.ControlPlaneAuditFilter{Action: "task.handoff"})
	if err != nil {
		t.Fatal(err)
	}
	if len(audits) != 1 {
		t.Fatalf("control_plane_audits 应落 1 行，got %d", len(audits))
	}
	var detail map[string]any
	if err := json.Unmarshal([]byte(audits[0].Detail), &detail); err != nil {
		t.Fatalf("audit detail 解析失败: %v (%s)", err, audits[0].Detail)
	}
	if detail["task_id"] != claimed.ID || detail["handoff_from"] != "runner-a" ||
		detail["handoff_to"] != "runner-b" || detail["reason"] != "节点故障" {
		t.Fatalf("audit detail 字段失真: %v", detail)
	}
	got, err := st.GetTask(context.Background(), claimed.ID)
	if err != nil {
		t.Fatal(err)
	}
	arts := map[string]string{}
	if err := json.Unmarshal([]byte(got.ArtifactsJSON), &arts); err != nil {
		t.Fatalf("artifacts 解析失败: %v (%s)", err, got.ArtifactsJSON)
	}
	if arts[storage.ArtifactHandoffFrom] != "runner-a" || arts[storage.ArtifactHandoffTo] != "runner-b" ||
		arts[storage.ArtifactHandoffEpoch] != "2" || arts[storage.ArtifactHandoffAt] == "" ||
		strings.TrimSpace(arts[storage.ArtifactHandoffReason]) == "" {
		t.Fatalf("任务 artifacts 接管审计缺失: %v", arts)
	}
}

// 跨仓拒绝（taskVisible）+ 不存在 404：越仓不得动租约/任务态。
func TestHandoffTaskCrossRepoAndNotFound(t *testing.T) {
	s, st, claimed := handoffTestSvc(t)
	other := ContextWithTokenRepos(ContextWithScope(context.Background(), "admin"), "gitea:other/*")
	if _, status := s.HandoffTask(other, claimed.ID, "", ""); status != http.StatusForbidden {
		t.Fatalf("跨仓接管应 403，got %d", status)
	}
	if got, _ := st.GetTask(context.Background(), claimed.ID); got.Status != storage.StatusRunning || got.ExecEpoch != 1 {
		t.Fatalf("跨仓拒绝不得动任务: status=%s epoch=%d", got.Status, got.ExecEpoch)
	}
	if _, status := s.HandoffTask(adminCtx(), "no-such-task", "", ""); status != http.StatusNotFound {
		t.Fatalf("不存在任务应 404，got %d", status)
	}
	// 约束内 admin 可接管。
	mine := ContextWithTokenRepos(ContextWithScope(context.Background(), "admin"), "gitea:myorg/*")
	resp, status := s.HandoffTask(mine, claimed.ID, "", "")
	if status != http.StatusOK {
		t.Fatalf("约束内接管应 200，got %d", status)
	}
	if resp == nil || resp.TaskId != claimed.ID {
		t.Fatalf("回执 = %+v", resp)
	}
	var _ *argus.TaskHandoffResponse = resp
}
