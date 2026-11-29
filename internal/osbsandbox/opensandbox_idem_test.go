// opensandbox_idem_test.go —— 执行标识幂等的回归面（对账先于创建/复用/元数据
// 认人），独立成文件随 400 行阈值（与 opensandbox_test.go 同批判据）。
package osbsandbox

import (
	"context"
	"strings"
	"testing"

	"github.com/yi-nology/goagent-kernel/backend"
)

// TestOpenSandboxExecutionID 执行标识：对账先于创建，命中即复用；对账失败拒绝创建。
func TestOpenSandboxExecutionID(t *testing.T) {
	t.Run("对账命中：不发第二次创建，复用既有沙箱", func(t *testing.T) {
		f := &fakeOSB{
			listItems:  []osbSandboxRef{{ID: "sb-live", Status: osbSandboxStatus{State: "Running"}}},
			sseDefault: sseOK("ok\n", ""),
		}
		o, _ := newFakeOSB(t, f)
		res, err := o.Exec(context.Background(), backend.Job{
			Image: "img", Args: []string{"run"}, ExecutionID: "exec-1",
		})
		if err != nil {
			t.Fatalf("Exec 失败：%v", err)
		}
		if res.Detail.(map[string]any)["sandbox_id"] != "sb-live" || res.Detail.(map[string]any)["reused"] != true {
			t.Fatalf("应复用既有沙箱：%+v", res.Detail)
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		if len(f.createBodies) != 0 {
			t.Fatal("对账命中不得再创建")
		}
	})

	t.Run("终态沙箱不算命中：照常创建", func(t *testing.T) {
		f := &fakeOSB{
			listItems:  []osbSandboxRef{{ID: "sb-dead", Status: osbSandboxStatus{State: "Terminated"}}},
			sseDefault: sseOK("", ""),
		}
		o, _ := newFakeOSB(t, f)
		_, err := o.Exec(context.Background(), backend.Job{
			Image: "img", Args: []string{"run"}, ExecutionID: "exec-1",
		})
		if err != nil {
			t.Fatalf("Exec 失败：%v", err)
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		if len(f.createBodies) != 1 {
			t.Fatal("终态沙箱不得被复用")
		}
	})

	t.Run("对账查询失败：fail-closed 拒绝创建", func(t *testing.T) {
		f := &fakeOSB{listStatus: 500, sseDefault: sseOK("", "")}
		o, _ := newFakeOSB(t, f)
		_, err := o.Exec(context.Background(), backend.Job{
			Image: "img", Args: []string{"run"}, ExecutionID: "exec-1",
		})
		if err == nil || !strings.Contains(err.Error(), "对账查询失败") {
			t.Fatalf("对账失败必须拒绝创建：%v", err)
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		if len(f.createBodies) != 0 {
			t.Fatal("对账不了就不许创建")
		}
	})

	t.Run("创建元数据骑执行标识（对账的认人点）", func(t *testing.T) {
		f := &fakeOSB{sseDefault: sseOK("", "")}
		o, _ := newFakeOSB(t, f)
		_, err := o.Exec(context.Background(), backend.Job{
			Image: "img", Args: []string{"run"}, ExecutionID: "exec-9",
		})
		if err != nil {
			t.Fatalf("Exec 失败：%v", err)
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		md := f.createBodies[0].Metadata
		if md["execution-id"] != "exec-9" || !strings.HasPrefix(md["name"], "gak-exec-9") {
			t.Fatalf("元数据不符：%v", md)
		}
	})
}
