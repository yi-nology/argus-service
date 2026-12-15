// stream_test.go —— B2-b：会话能力映射、fail-closed 与流式事件映射。
package adapter_acpx

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/oagentkit/tools/acpx"

	"github.com/yi-nology/argus/internal/harness"
	"github.com/yi-nology/argus/internal/plugin"
)

func TestMapAcpxEvent(t *testing.T) {
	cases := []struct {
		name    string
		ev      acpx.Event
		wantTyp string
		wantOK  bool
	}{
		{"text → output", acpx.Event{Type: acpx.EventText, Text: "hello"}, harness.EventOutput, true},
		{"thinking → output", acpx.Event{Type: acpx.EventThinking, Text: "hmm"}, harness.EventOutput, true},
		{"error → output（终态走返回值）", acpx.Event{Type: acpx.EventError, Text: "boom"}, harness.EventOutput, true},
		{"tool_call → tool", acpx.Event{Type: acpx.EventToolCall, Tool: "Read", Text: "f"}, harness.EventTool, true},
		{"tool_result → tool", acpx.Event{Type: acpx.EventToolResult, Tool: "Read"}, harness.EventTool, true},
		{"result 不透出（终态由 finish 发布）", acpx.Event{Type: acpx.EventResult, Text: "done"}, "", false},
		{"text 空白不透出", acpx.Event{Type: acpx.EventText, Text: "  "}, "", false},
		{"未知类型原文透传", acpx.Event{Type: "quantum", Raw: json.RawMessage(`{"x":1}`)}, harness.EventOutput, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			typ, payload, ok := mapAcpxEvent(tc.ev)
			if ok != tc.wantOK {
				t.Fatalf("ok = %v, want %v", ok, tc.wantOK)
			}
			if typ != tc.wantTyp {
				t.Fatalf("typ = %q, want %q", typ, tc.wantTyp)
			}
			if ok && len(payload) == 0 {
				t.Fatal("透出事件不应空载荷")
			}
		})
	}
	// tool 载荷三元组：kind/tool/text 保真。
	_, payload, ok := mapAcpxEvent(acpx.Event{Type: acpx.EventToolCall, Tool: "Bash", Text: "git st"})
	if !ok {
		t.Fatal("tool_call 应透出")
	}
	var m map[string]string
	if err := json.Unmarshal(payload, &m); err != nil {
		t.Fatalf("tool 载荷应为 JSON: %v", err)
	}
	if m["kind"] != acpx.EventToolCall || m["tool"] != "Bash" || m["text"] != "git st" {
		t.Fatalf("tool 载荷三元组失真: %v", m)
	}
}

// B2-b 能力映射：SupportsSessionResume 跟随 agent 自身声明。
func TestSupportsSessionResume(t *testing.T) {
	if p := newTestPlugin(t, &stubAgent{name: "s"}); !p.SupportsSessionResume() {
		t.Fatal("桩全量声明 Session=true 应返回 true")
	}
	noSession := &stubAgent{name: "s", caps: &acpx.Capability{Sandbox: true}}
	if p := newTestPlugin(t, noSession); p.SupportsSessionResume() {
		t.Fatal("agent 未声明 Session 应返回 false")
	}
}

// B2-b fail-closed：agent 不支持续聊时非空 SessionID 显式落 unsupported，
// 且不启动 agent（零副作用）。
func TestInvokeSessionUnsupportedFailsClosed(t *testing.T) {
	sa := &stubAgent{name: "s", text: `[]`, caps: &acpx.Capability{Sandbox: true}}
	p := newTestPlugin(t, sa)
	task := reviewTask()
	task.SessionID = "sess-1"
	_, err := p.Invoke(context.Background(), task)
	if err == nil {
		t.Fatal("应拒绝非空 SessionID")
	}
	var ee *plugin.ExecutionError
	if !errors.As(err, &ee) || ee.Status != plugin.StatusUnsupported {
		t.Fatalf("应落 unsupported 终态: %v", err)
	}
	if sa.got.Prompt != "" {
		t.Fatal("fail-closed 不应启动 agent")
	}
	// SessionID 为空照常执行（能力缺失不拦非会话任务）。
	task.SessionID = ""
	if _, err := p.Invoke(context.Background(), task); err != nil {
		t.Fatalf("非会话任务不应被能力缺失拦截: %v", err)
	}
}

// B2-b 流式：InvokeStream 把 acpx 事件映射进 harness 事件流，SessionID 透传。
func TestInvokeStreamMapsEvents(t *testing.T) {
	sa := &stubAgent{
		name: "s",
		text: `[{"file":"a.go","line":1,"severity":"low","comment":"x"}]`,
		emit: []acpx.Event{
			{Type: acpx.EventText, Text: "thinking..."},
			{Type: acpx.EventToolCall, Tool: "Read", Text: "a.go"},
			{Type: acpx.EventResult, Text: "done"}, // 不透出
		},
	}
	p := newTestPlugin(t, sa)
	task := reviewTask()
	task.SessionID = "sess-9"

	var events []harness.Event
	res, err := p.InvokeStream(context.Background(), task, func(ev harness.Event) {
		events = append(events, ev)
	})
	if err != nil || res.Status != plugin.StatusCompleted {
		t.Fatalf("InvokeStream = %+v, %v", res, err)
	}
	if sa.got.SessionID != "sess-9" {
		t.Fatalf("SessionID 未透传: %+v", sa.got)
	}
	if len(events) != 2 {
		t.Fatalf("应透出 2 条中间事件（result 不双写）: %+v", events)
	}
	if events[0].Type != harness.EventOutput || string(events[0].Payload) != "thinking..." {
		t.Fatalf("event[0] = %+v", events[0])
	}
	if events[1].Type != harness.EventTool || !strings.Contains(string(events[1].Payload), `"tool":"Read"`) {
		t.Fatalf("event[1] = %+v", events[1])
	}
}
