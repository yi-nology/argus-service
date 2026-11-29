// service_dryrun_test.go —— G6 评测模式控制面（POST /controlplane/tasks/dry-run）
// 的 service 面行为套件：pending 可切/终态 409/无权限 403/坏输入 400/不存在 404。
package service

import (
	"context"
	"net/http"
	"testing"

	argus "github.com/yi-nology/argus/biz/model/argus"
	"github.com/yi-nology/argus/internal/storage"
)

// TestSetTaskDryRun G6 控制面评测模式：pending 可切、终态 409、无权限 403、
// 坏输入 400、任务不存在 404。
func TestSetTaskDryRun(t *testing.T) {
	svc, st := newControlPlaneSvc(t)
	seed := func(id, status string) {
		t.Helper()
		task := &storage.Task{ID: id, Kind: "code_review", Platform: "github",
			Owner: "acme", Repo: "app", Number: "2", Status: status}
		if err := st.CreateTask(context.Background(), task); err != nil {
			t.Fatal(err)
		}
	}
	seed("t-dry-pending", storage.StatusPending)
	seed("t-dry-done", storage.StatusDone)

	// pending 可切：开 → 关 往返。
	resp, code := svc.SetTaskDryRun(adminCtx(), &argus.ControlPlaneSetDryRunRequest{
		TaskID: "t-dry-pending", DryRun: true, Reason: strptr("eval")})
	if code != http.StatusOK || resp == nil || !resp.DryRun {
		t.Fatalf("开评测模式: code=%d resp=%+v", code, resp)
	}
	got, _ := st.GetTask(context.Background(), "t-dry-pending")
	if got == nil || !got.DryRun {
		t.Fatal("存储面 DryRun 应为 true")
	}
	resp, code = svc.SetTaskDryRun(adminCtx(), &argus.ControlPlaneSetDryRunRequest{
		TaskID: "t-dry-pending", DryRun: false})
	if code != http.StatusOK || resp.DryRun {
		t.Fatalf("关评测模式: code=%d resp=%+v", code, resp)
	}

	// 终态拒绝（存储 ErrTaskNotToggleable → 409）。
	if _, code := svc.SetTaskDryRun(adminCtx(), &argus.ControlPlaneSetDryRunRequest{
		TaskID: "t-dry-done", DryRun: true}); code != http.StatusConflict {
		t.Fatalf("终态应 409，got %d", code)
	}
	// 无权限（非 admin scope）→ 403。
	if _, code := svc.SetTaskDryRun(context.Background(), &argus.ControlPlaneSetDryRunRequest{
		TaskID: "t-dry-pending", DryRun: true}); code != http.StatusForbidden {
		t.Fatalf("非 admin 应 403，got %d", code)
	}
	// 坏输入 → 400；不存在 → 404。
	if _, code := svc.SetTaskDryRun(adminCtx(), &argus.ControlPlaneSetDryRunRequest{}); code != http.StatusBadRequest {
		t.Fatalf("缺 task_id 应 400，got %d", code)
	}
	if _, code := svc.SetTaskDryRun(adminCtx(), &argus.ControlPlaneSetDryRunRequest{
		TaskID: "t-missing", DryRun: true}); code != http.StatusNotFound {
		t.Fatalf("不存在应 404，got %d", code)
	}
}
