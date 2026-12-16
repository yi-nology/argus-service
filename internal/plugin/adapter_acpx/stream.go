// stream.go —— B2-b 流式与会话面：harness.StreamingPlugin / SessionResumer 的
// adapter_acpx 实现。acpx 流式事件映射到 harness 中间事件词表；started/终态
// 由 harness 生命周期发布，插件不双写。
package adapter_acpx

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/oagentkit/tools/acpx"

	"github.com/yi-nology/argus/internal/harness"
	"github.com/yi-nology/argus/internal/plugin"
)

// InvokeStream 实现 harness.StreamingPlugin：执行链与 Invoke 同源（invoke），
// acpx 事件经 mapAcpxEvent 映射后回调。回调约束同 acpx.RunRequest.OnEvent
// ——在子进程 stdout 消费 goroutine 里同步执行，不得阻塞/panic。
func (p *Plugin) InvokeStream(ctx context.Context, task plugin.Task,
	onEvent func(harness.Event)) (plugin.Result, error) {
	return p.invoke(ctx, task, func(ev acpx.Event) {
		if typ, payload, ok := mapAcpxEvent(ev); ok {
			onEvent(harness.Event{Type: typ, Payload: payload})
		}
	})
}

// SupportsSessionResume 实现 harness.SessionResumer（B2-b 能力映射）：
// 跟随 agent 自身声明（codex 无续聊；claude --resume / opencode --session 有）。
// harness.Start 据此拒绝非空 SessionID（fail-closed），invoke 内另有同款预检。
func (p *Plugin) SupportsSessionResume() bool {
	return p.agent.Capabilities().Session
}

// mapAcpxEvent acpx 流式事件 → harness 中间事件（B2-b）。
//
//   - text/thinking/error → output（词表无 reasoning/error 中间位；error 的
//     终态语义仍由返回值走 harness finish，这里只做过程透出）；
//   - tool_call/tool_result → tool（JSON 载荷保留 kind/tool/text 三元组）；
//   - result → 不透出（终态由 harness finish 发布，避免双写）；
//   - 未知类型 → 原文透传 output，不静默丢（词表外演进可观察）。
//
// 返回 ok=false 表示该事件不进流。
func mapAcpxEvent(ev acpx.Event) (typ string, payload []byte, ok bool) {
	switch ev.Type {
	case acpx.EventText, acpx.EventThinking, acpx.EventError:
		text := strings.TrimSpace(ev.Text)
		if text == "" {
			text = strings.TrimSpace(string(ev.Raw))
		}
		if text == "" {
			return "", nil, false
		}
		return harness.EventOutput, []byte(text), true
	case acpx.EventToolCall, acpx.EventToolResult:
		payload, _ = json.Marshal(map[string]string{
			"kind": ev.Type, "tool": ev.Tool, "text": ev.Text,
		})
		return harness.EventTool, payload, true
	case acpx.EventResult:
		return "", nil, false
	default:
		if len(ev.Raw) > 0 {
			return harness.EventOutput, ev.Raw, true
		}
		if strings.TrimSpace(ev.Text) != "" {
			return harness.EventOutput, []byte(ev.Text), true
		}
		return "", nil, false
	}
}

// 编译期断言：本适配器是流式 + 会话感知插件（harness.FromPlugin 据此声明
// Streaming/SessionResume 能力）。
var (
	_ harness.StreamingPlugin = (*Plugin)(nil)
	_ harness.SessionResumer  = (*Plugin)(nil)
)
