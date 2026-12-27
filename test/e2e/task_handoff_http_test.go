// task_handoff_http_test.go —— POST /tasks/:taskId/handoff（#346 V14-b）HTTP 契约：
// 权限档拒绝（read/ci/跨仓 admin 403）、接管成功 200（任务回 pending、租约
// epoch+1、artifacts 审计落地）、不可接管 409、旧执行体零外部写、接管方重跑成功。
package e2e

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/yi-nology/argus/internal/storage"
)

func seedRunningTaskWithLease(t *testing.T, s *stack, runner, number string) *storage.Task {
	t.Helper()
	ctx := context.Background()
	s.store.RunnerID = runner
	task := storage.NewTask("code_review", "gitea", "myorg", "app", number)
	task.Status = storage.StatusPending
	if err := s.store.CreateTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	claimed, ok, err := s.store.ClaimNextPending(ctx)
	if err != nil || !ok {
		t.Fatalf("ClaimNextPending ok=%v err=%v", ok, err)
	}
	if claimed.ExecEpoch != 1 {
		t.Fatalf("首领 epoch = %d, want 1", claimed.ExecEpoch)
	}
	return claimed
}

func TestTaskHandoffHTTP(t *testing.T) {
	s := newStack(t, stackOpts{
		apiTokens: "tok-r:read,tok-c:ci,tok-a:admin@gitea:myorg/*,tok-x:admin@gitea:other/*,tok-s:admin",
	})
	claimed := seedRunningTaskWithLease(t, s, "runner-http-a", "1")

	t.Run("permission_tiers_denied", func(t *testing.T) {
		for _, tc := range []struct{ name, tok string }{
			{"read 档", "tok-r"}, {"ci 档", "tok-c"}, {"跨仓 admin", "tok-x"},
		} {
			code, _ := authzDo(t, s, http.MethodPost, "/tasks/"+claimed.ID+"/handoff", tc.tok, "")
			if code != http.StatusForbidden {
				t.Fatalf("%s 接管 = %d（期望 403）", tc.name, code)
			}
		}
		if got, _ := s.store.GetTask(context.Background(), claimed.ID); got.Status != storage.StatusRunning || got.ExecEpoch != 1 {
			t.Fatalf("拒绝路径动了任务: status=%s epoch=%d", got.Status, got.ExecEpoch)
		}
	})

	t.Run("handoff_ok_and_fenced_old_executor", func(t *testing.T) {
		code, body := authzDo(t, s, http.MethodPost,
			"/tasks/"+claimed.ID+"/handoff?to=runner-http-b&reason=node-fault", "tok-a", "")
		if code != http.StatusOK {
			t.Fatalf("接管 = %d body=%s（期望 200）", code, body)
		}
		if !strings.Contains(body, `"status":"pending"`) || !strings.Contains(body, `"handoffFrom":"runner-http-a"`) {
			t.Fatalf("接管回执形态不符: %s", body)
		}
		ctx := context.Background()
		got, err := s.store.GetTask(ctx, claimed.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.Status != storage.StatusPending || got.ExecEpoch != 2 || got.RunnerID != "" {
			t.Fatalf("接管后任务 = status=%s epoch=%d runner=%q", got.Status, got.ExecEpoch, got.RunnerID)
		}
		arts := map[string]string{}
		if err := json.Unmarshal([]byte(got.ArtifactsJSON), &arts); err != nil {
			t.Fatalf("artifacts 解析失败: %v", err)
		}
		if arts[storage.ArtifactHandoffFrom] != "runner-http-a" || arts[storage.ArtifactHandoffTo] != "runner-http-b" ||
			arts[storage.ArtifactHandoffEpoch] != "2" || arts[storage.ArtifactHandoffReason] != "node-fault" {
			t.Fatalf("接管 artifacts 失真: %v", arts)
		}
		audits, err := s.store.ListControlPlaneAudits(ctx, storage.ControlPlaneAuditFilter{Action: "task.handoff"})
		if err != nil || len(audits) != 1 {
			t.Fatalf("审计应落 1 行: n=%d err=%v", len(audits), err)
		}
		// 旧执行体（旧 epoch）终态写入被围栏拒绝 → 零外部写基础（不覆盖接管后任务态）。
		fenced, err := s.store.FinishTaskFencedWithOpts(ctx, claimed.ID, storage.StatusFailed, "", "", "", "lost", 0, 0,
			storage.FinishOptions{ExecEpoch: claimed.ExecEpoch})
		if err != nil || !fenced {
			t.Fatalf("旧执行体终态应 fenced: fenced=%v err=%v", fenced, err)
		}
		// 接管方重跑成功。
		s.store.RunnerID = "runner-http-b"
		fresh, ok, err := s.store.ClaimNextPending(ctx)
		if err != nil || !ok || fresh.ID != claimed.ID || fresh.ExecEpoch != 3 {
			t.Fatalf("接管方领取: ok=%v err=%v task=%+v", ok, err, fresh)
		}
		fenced, err = s.store.FinishTaskFencedWithOpts(ctx, claimed.ID, storage.StatusDone, "approve", "重跑报告", "{}", "", 0, 0,
			storage.FinishOptions{ExecEpoch: fresh.ExecEpoch})
		if err != nil || fenced {
			t.Fatalf("接管方终态应成功: fenced=%v err=%v", fenced, err)
		}
		if done, _ := s.store.GetTask(ctx, claimed.ID); done.Status != storage.StatusDone || done.Report != "重跑报告" {
			t.Fatalf("接管方终态 = %s / %q", done.Status, done.Report)
		}
	})

	t.Run("second_handoff_conflict_and_not_found", func(t *testing.T) {
		claimed2 := seedRunningTaskWithLease(t, s, "runner-http-a", "2")
		if code, _ := authzDo(t, s, http.MethodPost, "/tasks/"+claimed2.ID+"/handoff", "tok-s", ""); code != http.StatusOK {
			t.Fatalf("部署超管接管 = %d（期望 200）", code)
		}
		if code, _ := authzDo(t, s, http.MethodPost, "/tasks/"+claimed2.ID+"/handoff", "tok-s", ""); code != http.StatusConflict {
			t.Fatalf("已回队任务二次接管 = %d（期望 409）", code)
		}
		if code, _ := authzDo(t, s, http.MethodPost, "/tasks/no-such-task/handoff", "tok-s", ""); code != http.StatusNotFound {
			t.Fatalf("不存在任务接管 = %d（期望 404）", code)
		}
	})
}
