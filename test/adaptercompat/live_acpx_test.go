// live_acpx_test.go —— 真实 acpx 实弹（ARGUS_COMPAT_LIVE=1 显式开启）。
//
// 缺省跳过：不烧模型额度、不依赖网络/凭证。开启后用本机真实 codex 跑最小
// 审查任务，验证「guard 判据 → provider → kernel backend → acpx CLI」全链
// 与 findings/envelope 解析面（B2-b 的 SessionID/OnEvent 透传在同一链路上）。
//
// 断言口径分两层（模型产出有方差，链路正确性不押在内容上）：
//   - 链路面（恒断言）：有界收敛、终态在词表内、不 panic 不挂死；
//   - 解析面（仅 completed 时）：findings 词表归一（适配器解析失败本就落
//     failed，completed 即解析已通过）。
package adaptercompat

import (
	"context"
	"errors"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/oekit/logx"

	"github.com/yi-nology/argus/internal/harness"
	"github.com/yi-nology/argus/internal/plugin"
	"github.com/yi-nology/argus/internal/plugin/adapter_acpx"
)

// liveTimeout 真实 CLI agent 上界（模型推理 1~3 分钟属正常；到点即失败，
// 不静默延长）。
const liveTimeout = 3 * time.Minute

// liveSkip 未开实弹返回 true。
func liveSkip(t *testing.T) {
	t.Helper()
	if os.Getenv("ARGUS_COMPAT_LIVE") == "" {
		t.Skip("ARGUS_COMPAT_LIVE 未设置（真实二进制实弹需显式开启）")
	}
}

// liveCodexPlugin 构造真实 codex 只读插件（二进制缺失 = 环境不齐，跳过）。
func liveCodexPlugin(t *testing.T) plugin.AgentPlugin {
	t.Helper()
	p, err := adapter_acpx.NewWithOptions(plugin.AgentManifest{
		Name: "live-codex", Skills: []string{plugin.SkillCodeReview},
	}, adapter_acpx.Options{Agent: "codex", Sandbox: "readonly"}, nil, logx.Nop())
	if err != nil {
		if errors.Is(err, adapter_acpx.ErrBinaryMissing) {
			t.Skip("codex 二进制缺失")
		}
		t.Fatalf("构造 codex 插件: %v", err)
	}
	return p
}

func liveTask(mode string) plugin.Task {
	task := plugin.Task{
		ID:   "live-" + strconv.Itoa(int(time.Now().UnixNano()%1e6)),
		Kind: "code_review",
		PR:   plugin.PRContext{Platform: "live", Owner: "acme", Repo: "demo", Number: "1"},
		Diff: &plugin.DiffContext{Text: "diff --git a/main.go b/main.go\n--- a/main.go\n+++ b/main.go\n@@ -1,3 +1,4 @@\n package main\n \n func f() int { return 0 }"},
	}
	task.Artifacts = map[string]string{}
	if mode != "" {
		task.Artifacts[plugin.ArtifactDelegatedMode] = mode
	}
	return task
}

// TestLiveAcpxCodexFindings 实弹：真实 codex 只读审查 → legacy findings JSON
// 解析链路（B2-b SessionID/OnEvent 透传在同一链路上经过 ctx 侧信道）。
func TestLiveAcpxCodexFindings(t *testing.T) {
	liveSkip(t)
	p := liveCodexPlugin(t)
	ctx, cancel := context.WithTimeout(context.Background(), liveTimeout)
	defer cancel()

	var events int
	res, err := p.(harness.StreamingPlugin).InvokeStream(ctx, liveTask(""), func(harness.Event) { events++ })
	if err != nil {
		// 链路失败（判据拒绝/超时哨兵/解析失败）都是真信号，不吞。
		t.Fatalf("实弹执行失败: %v", err)
	}
	if res.Status != plugin.StatusCompleted && res.Status != plugin.StatusPartial {
		t.Fatalf("终态 %q 应为 completed/partial（findings 模式）", res.Status)
	}
	for _, f := range res.Findings {
		if f.By != "live-codex" {
			t.Fatalf("findings 归属失真: %+v", f)
		}
	}
	t.Logf("findings=%d events=%d usage=%+v", len(res.Findings), events, res.Usage)
}

// TestLiveAcpxCodexEnvelope 实弹：delegated 模式 → argus.harness.review/v1
// envelope 解析（完整委派契约，V11 B3-b）。
func TestLiveAcpxCodexEnvelope(t *testing.T) {
	liveSkip(t)
	p := liveCodexPlugin(t)
	ctx, cancel := context.WithTimeout(context.Background(), liveTimeout)
	defer cancel()

	res, err := p.Invoke(ctx, liveTask("code_review"))
	if err != nil {
		t.Fatalf("实弹委派执行失败: %v", err)
	}
	if res.Status == "" {
		t.Fatal("envelope 模式终态不得为空（缺省 completed 也应显式）")
	}
	if res.Status != plugin.StatusCompleted {
		// partial/failed 是 envelope 合法终态（缺失面已声明）；链路断言只到
		// 词表内，内容方差不押注。
		t.Logf("envelope 终态 %q（%v）", res.Status, res.Notes)
	}
	t.Logf("status=%s findings=%d notes=%s", res.Status, len(res.Findings), res.Notes)
}

// TestLiveAcpxSessionGate 实弹能力面（零模型调用）：codex 无续聊声明
// （Capability.Session=false）→ 非空 SessionID 显式落 unsupported。
func TestLiveAcpxSessionGate(t *testing.T) {
	liveSkip(t)
	p := liveCodexPlugin(t)
	if sp, ok := p.(harness.SessionResumer); ok && sp.SupportsSessionResume() {
		t.Fatal("codex 不应声明会话续跑能力")
	}
	task := liveTask("")
	task.SessionID = "sess-live"
	_, err := p.Invoke(context.Background(), task)
	var ee *plugin.ExecutionError
	if !errors.As(err, &ee) || ee.Status != plugin.StatusUnsupported {
		t.Fatalf("应落 unsupported: %v", err)
	}
}
