package codexparse

import (
	"strings"
	"testing"
	"unicode/utf8"
)

// TestScanLine_SessionAliases 会话标识多键名判据（tools#225，以 runtime 侧
// 全量版为准）：snake/camel 主键 + thread/session 嵌套 id，取第一个非空。
func TestScanLine_SessionAliases(t *testing.T) {
	tests := []struct {
		line string
		want string
	}{
		{`{"type":"session.created","thread_id":"t1"}`, "t1"},
		{`{"type":"session.created","session_id":"s1"}`, "s1"},
		{`{"type":"session.created","conversation_id":"c1"}`, "c1"},
		{`{"type":"session.created","threadId":"t2"}`, "t2"},
		{`{"type":"session.created","sessionId":"s2"}`, "s2"},
		{`{"type":"session.created","thread":{"id":"n1"}}`, "n1"},
		{`{"type":"session.created","session":{"id":"n2"}}`, "n2"},
		{`{"type":"item.completed","item":{"item_type":"assistant_message","text":"hi"}}`, ""},
	}
	for _, tt := range tests {
		if got := ScanLine(tt.line).Session; got != tt.want {
			t.Errorf("ScanLine(%s).Session = %q，want %q", tt.line, got, tt.want)
		}
	}
}

// TestScanLine_MessageShapes 消息多形态判据：裸事件 / item.*（type 与
// item_type 两种字段名）/ message(role=assistant) / response.completed。
func TestScanLine_MessageShapes(t *testing.T) {
	tests := []struct {
		line string
		want string
	}{
		{`{"type":"agent_message","text":"裸事件"}`, "裸事件"},
		{`{"type":"assistant_message","text":"别名形态"}`, "别名形态"},
		{`{"type":"item.completed","item":{"type":"agent_message","text":"item.type"}}`, "item.type"},
		{`{"type":"item.completed","item":{"item_type":"assistant_message","text":"item_type"}}`, "item_type"},
		{`{"type":"item.completed","item":{"item_type":"assistant_message","content":[{"text":"分段"},{"text":"拼接"}]}}`, "分段拼接"},
		{`{"type":"message","role":"assistant","content":"直出"}`, "直出"},
		{`{"type":"message","role":"user","content":"用户消息不算"}`, ""},
		{`{"type":"response.completed","response":{"output":[{"text":"响应块"}]}}`, "响应块"},
		{`{"type":"item.completed","item":{"item_type":"reasoning","text":"思考不算"}}`, ""},
	}
	for _, tt := range tests {
		if got := ScanLine(tt.line).Message; got != tt.want {
			t.Errorf("ScanLine(%s).Message = %q，want %q", tt.line, got, tt.want)
		}
	}
}

// TestScanLine_FailureShapes 失败判据：error / turn.failed / 含 failed 的
// 类型 / error.message 嵌套 / item error。
func TestScanLine_FailureShapes(t *testing.T) {
	tests := []struct {
		line string
		want string
	}{
		{`{"type":"error","message":"boom"}`, "boom"},
		{`{"type":"turn.failed","message":"轮失败"}`, "轮失败"},
		{`{"type":"stream_error","error":"流断"}`, "流断"},
		{`{"type":"task.failed","error":{"message":"嵌套"}}`, "嵌套"},
		{`{"type":"item.completed","item":{"type":"error","message":"条目错"}}`, "条目错"},
		{`{"type":"turn.completed","usage":{"total_tokens":9}}`, ""},
	}
	for _, tt := range tests {
		if got := ScanLine(tt.line).Failure; got != tt.want {
			t.Errorf("ScanLine(%s).Failure = %q，want %q", tt.line, got, tt.want)
		}
	}
}

// TestScanLine_UsageAliases 用量别名归一 + 「只有费用不冒充用量」+ total 补齐。
func TestScanLine_UsageAliases(t *testing.T) {
	tests := []struct {
		line    string
		want    Usage
		hasWant bool
	}{
		{`{"type":"turn.completed","usage":{"input_tokens":10,"output_tokens":5}}`, Usage{10, 5, 15}, true},
		{`{"type":"turn.completed","usage":{"prompt_tokens":10,"completion_tokens":5}}`, Usage{10, 5, 15}, true},
		{`{"type":"turn.completed","usage":{"inputTokens":1,"outputTokens":2,"totalTokens":9}}`, Usage{1, 2, 9}, true},
		{`{"type":"turn.completed","token_usage":{"input_tokens":3}}`, Usage{3, 0, 3}, true},
		{`{"type":"turn.completed","tokenUsage":{"output_tokens":4}}`, Usage{0, 4, 4}, true},
		{`{"type":"turn.completed","total_cost_usd":0.03}`, Usage{}, false}, // 只有费用：不冒充
		{`{"type":"turn.completed","usage":{"unknown_key":1}}`, Usage{}, false},
		{`{"type":"item.completed","item":{"item_type":"assistant_message","text":"x"}}`, Usage{}, false},
	}
	for _, tt := range tests {
		f := ScanLine(tt.line)
		if f.HasUsage != tt.hasWant || f.Usage != tt.want {
			t.Errorf("ScanLine(%s).Usage = %+v has=%v，want %+v has=%v", tt.line, f.Usage, f.HasUsage, tt.want, tt.hasWant)
		}
	}
}

// TestScanLine_BadLine 非法行留码点对齐样本；全量扫描收集 + 事实面归拢。
func TestScanLine_BadLine(t *testing.T) {
	f := ScanLine("这不是 JSON{{{")
	if f.BadLine == "" {
		t.Fatal("坏行应留样本")
	}
	if !utf8.ValidString(f.BadLine) {
		t.Fatalf("样本必须合法 UTF-8: %q", f.BadLine)
	}
	long := `{"broken":"` + strings.Repeat("中", 300)
	sample := ScanLine(long).BadLine
	if !utf8.ValidString(sample) || len(sample) > 210 {
		t.Fatalf("样本应码点对齐且 ≤200 字节+省略号: len=%d", len(sample))
	}
}

// TestScan_WholeOutputPolicy 全量收拢政策：最后一条消息生效、用量逐字段取
// 最后一个非零、坏行全收集、会话跨事件保留。
func TestScan_WholeOutputPolicy(t *testing.T) {
	stdout := strings.Join([]string{
		`{"type":"session.created","thread_id":"t-9"}`,
		`{"type":"item.completed","item":{"item_type":"assistant_message","text":"第一版"}}`,
		`{"type":"turn.completed","usage":{"input_tokens":10,"output_tokens":2}}`,
		`garbage-line`,
		`{"type":"item.completed","item":{"item_type":"assistant_message","text":"最终版"}}`,
		`{"type":"turn.completed","usage":{"input_tokens":25,"total_tokens":30}}`,
	}, "\n")
	s := Scan(stdout)
	if s.Session != "t-9" {
		t.Fatalf("会话: %q", s.Session)
	}
	if s.Message != "最终版" {
		t.Fatalf("最后一条消息生效: %q", s.Message)
	}
	// 用量逐字段取最后一个非零：prompt=25（后者），completion=2（前者保留，后者未给），
	// total=30（后者显式给出）
	if s.Usage != (Usage{25, 2, 30}) {
		t.Fatalf("用量逐字段归拢: %+v", s.Usage)
	}
	if len(s.BadLines) != 1 || !strings.Contains(s.BadLines[0], "garbage") {
		t.Fatalf("坏行收集: %v", s.BadLines)
	}
	if !s.HasUsage {
		t.Fatal("HasUsage 应为真")
	}
}
