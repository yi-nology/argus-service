// compat_matrix_test.go —— 契约矩阵：Manifest/Describe/有界调用/状态词表/Cancel。
package adaptercompat

import (
	"context"
	"testing"

	"github.com/yi-nology/argus/internal/harness"
	"github.com/yi-nology/argus/internal/plugin"
)

func validTerminal(status plugin.ExecutionStatus) bool {
	switch status {
	case plugin.StatusCompleted, plugin.StatusPartial, plugin.StatusFailed,
		plugin.StatusTimeout, plugin.StatusCancelled, plugin.StatusUnsupported,
		plugin.StatusUncertain:
		return true
	}
	return false
}

func TestAdapterContractMatrix(t *testing.T) {
	avail, skip := adapters(t)
	for name, why := range skip {
		t.Logf("skip %s：%s", name, why)
	}
	if len(avail) == 0 {
		t.Fatal("没有任何可构造适配器（builtin 应恒可用）")
	}
	for name, p := range avail {
		t.Run(name, func(t *testing.T) {
			// 契约 1：Manifest 身份完整。
			m := p.Manifest()
			if m.Name == "" || m.Kind == "" {
				t.Fatalf("Manifest 身份缺失：%+v", m)
			}
			// 契约 2：Harness Describe 能力声明可用。
			h := harness.FromPlugin(p)
			if h == nil {
				t.Fatal("FromPlugin 不应返回 nil")
			}
			desc, err := h.Describe(context.Background())
			if err != nil || desc.Name == "" {
				t.Fatalf("Describe 失败：err=%v desc=%+v", err, desc)
			}
			// 契约 3：有界调用必须收敛到执行词表内的终态（20s 上界）。
			ctx, cancel := context.WithTimeout(context.Background(), compatTimeout)
			defer cancel()
			task := plugin.Task{
				ID:   "compat-" + name,
				Kind: "code_review",
				PR:   prOf(name),
				Diff: diffOf(name),
			}
			task.Artifacts = map[string]string{}
			handle, err := h.Start(ctx, harness.Request{ExecutionID: task.ID, Task: task})
			if err != nil {
				t.Fatalf("Start：不支持的能力应显式拒绝（词表内），得到 %v", err)
			}
			res, err := h.Result(ctx, handle.ExecutionID)
			if err != nil && ctx.Err() == nil {
				t.Fatalf("Result 应在有界时间内返回：%v", err)
			}
			if ctx.Err() != nil {
				t.Fatalf("%s 在 %s 内未收敛（挂死消费者）", name, compatTimeout)
			}
			if res.Status != "" && !validTerminal(res.Status) {
				t.Fatalf("终态越词表：%q", res.Status)
			}
			// 契约 4：完成先到后 Cancel = false。
			if ok, _ := h.Cancel(context.Background(), handle.ExecutionID); ok {
				t.Fatal("终态后 Cancel 应返回 false")
			}
		})
	}
}

func prOf(name string) plugin.PRContext {
	return plugin.PRContext{Platform: "compat", Owner: "acme", Repo: name, Number: "1"}
}

func diffOf(name string) *plugin.DiffContext {
	return &plugin.DiffContext{Files: []plugin.DiffFile{{Path: name + "/a.go"}}}
}
