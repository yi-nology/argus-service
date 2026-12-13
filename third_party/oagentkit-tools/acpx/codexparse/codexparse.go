// Package codexparse —— `codex exec --json` JSONL 事件流的协议解析内核
// （tools#225 单源收编件）。
//
// codex 的事件流此前在两处各解析一份：本仓 acpx 的流式 handleLine（typed
// struct，只认 item_type 形态）与 goagent-runtime externalharness 的全量
// scanCodexEvents（map 遍历，会话多键名/消息多形态/用量别名判据最全）。
// 同协议两份判据各自演进即漂移——本包把「一行 JSONL → 事实面」的判定单源，
// 两个消费形态共用：
//
//   - 全量形态（[Scan]）：整段 stdout 按行扫描，最后一条消息生效、用量逐
//     字段取最后一个非零值、坏行收集样本——runtime externalharness 消费；
//   - 流式形态（[ScanLine]）：单事件粒度的事实面，累加/转发政策由消费方定
//     ——acpx handleLine 消费（turn.completed 逐轮累加、error 事件即时转发
//     的纪律不变）。
//
// 判据口径（以 runtime 侧全量版为准合并，tools#225）：
//
//   - 会话标识：thread_id / session_id / conversation_id / threadId /
//     sessionId 多键名 + thread/session 嵌套 id，取第一个非空；
//   - 消息：agent_message / assistant_message 裸事件、item.*（item 的
//     type / item_type 两种字段名都认）、message(role=assistant)、
//     response.completed(response.output)——最后一条生效；
//   - 失败：error / turn.failed / stream_error / 含 "failed" 的事件类型
//     → message / error / error.message；item 类型含 error → message；
//   - 用量：带 total_cost_usd 的「只有费用没 token 数」不冒充用量；
//     usage / token_usage / tokenUsage 键 + input/output/total 的
//     snake/camel/prompt/completion 别名；识别到任一键才算有用量；
//     total 缺失时补 prompt+completion；
//   - 坏行：非 JSON 行留 200 字节截断样本（码点对齐，不腰斩中文）。
//
// 生命周期: Experimental（新立包，消费方二轮打磨后随家族纪律定级）。
package codexparse

import (
	"encoding/json"
	"strings"

	"github.com/oekit/pkg/convert"
	"github.com/oekit/pkg/stringx"
)

// Usage token 用量（codex 事件流的归一口径）。
type Usage struct {
	PromptTokens     int64
	CompletionTokens int64
	TotalTokens      int64
}

// Fact 单个 JSONL 事件解析出的事实面。
type Fact struct {
	// Session 会话/线程标识（多键名兼容；非会话事件为空）。
	Session string
	// Message agent 消息文本（多形态兼容；非消息事件为空）。
	Message string
	// Failure 失败原因（error / turn.failed / 含 failed 的事件类型）。
	Failure string
	// Usage token 用量（HasUsage 为真时有效）。
	Usage Usage
	// HasUsage 事件是否带出了可识别的 token 用量（「只有费用没 token 数」
	// 不算——不冒充用量）。
	HasUsage bool
	// BadLine 该行不是合法 JSON 时的截断样本（码点对齐）；合法行为空。
	BadLine string
}

// Summary 全量扫描收拢的事实面（[Scan] 的产出）。
type Summary struct {
	Session  string
	Message  string // 最后一条消息生效
	Failure  string // 最后一条失败原因生效
	Usage    Usage  // 逐字段取最后一个非零值
	HasUsage bool
	BadLines []string // 不可解析行样本（保留首样本用于报错文案）
}

// ScanLine 解析单行 JSONL 事件。非 JSON 行返回 BadLine 样本（其余字段零值）；
// 合法但非事件的行返回零值 Fact。
func ScanLine(line string) Fact {
	var obj map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(line)), &obj); err != nil {
		return Fact{BadLine: truncateSample(line)}
	}
	var f Fact
	f.Session = sessionOf(obj)
	f.Message = messageOf(obj)
	f.Failure = failureOf(obj)
	f.Usage, f.HasUsage = usageOf(obj)
	return f
}

// Scan 全量扫描整段 stdout（按行拆分，空行跳过）。收拢政策：最后一条
// 消息/失败原因生效；用量逐字段取最后一个非零值；坏行样本全收集。
func Scan(stdout string) Summary {
	var s Summary
	for _, line := range strings.Split(stdout, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		f := ScanLine(line)
		if f.BadLine != "" {
			s.BadLines = append(s.BadLines, f.BadLine)
			continue
		}
		if f.Session != "" {
			s.Session = f.Session
		}
		if f.Message != "" {
			s.Message = f.Message
		}
		if f.Failure != "" {
			s.Failure = f.Failure
		}
		if f.HasUsage {
			s.HasUsage = true
			if f.Usage.PromptTokens != 0 {
				s.Usage.PromptTokens = f.Usage.PromptTokens
			}
			if f.Usage.CompletionTokens != 0 {
				s.Usage.CompletionTokens = f.Usage.CompletionTokens
			}
			if f.Usage.TotalTokens != 0 {
				s.Usage.TotalTokens = f.Usage.TotalTokens
			}
		}
	}
	return s
}

// sessionOf 从事件里取线程/会话标识（多种字段名，取第一个非空）。
func sessionOf(obj map[string]any) string {
	for _, key := range []string{"thread_id", "session_id", "conversation_id", "threadId", "sessionId"} {
		if v, ok := convert.MapGetString(obj, key); ok && v != "" {
			return v
		}
	}
	for _, key := range []string{"thread", "session"} {
		if nested, ok := obj[key].(map[string]any); ok {
			if v, ok := convert.MapGetString(nested, "id"); ok && v != "" {
				return v
			}
		}
	}
	return ""
}

// messageOf 从事件里取 agent 最终消息（兼容多种事件形态）。
func messageOf(obj map[string]any) string {
	switch strOf(obj["type"]) {
	case "agent_message", "assistant_message":
		return strOf(obj["text"])
	case "item.completed", "item.updated", "item.started":
		return messageItem(asMap(obj["item"]))
	case "message":
		if strOf(obj["role"]) != "assistant" {
			return ""
		}
		if s := strOf(obj["content"]); s != "" {
			return s
		}
		return collectText(obj["content"])
	case "response.completed":
		if resp := asMap(obj["response"]); resp != nil {
			return collectText(resp["output"])
		}
	}
	if item := asMap(obj["item"]); item != nil {
		if msg := messageItem(item); msg != "" {
			return msg
		}
	}
	return ""
}

// messageItem 消息形态的 item：type / item_type 两种字段名都认（事件流
// 版本差异是现实输入——runtime 侧读 type、acpx 流式侧读 item_type）。
func messageItem(item map[string]any) string {
	if item == nil {
		return ""
	}
	typ := strOf(item["type"])
	if typ == "" {
		typ = strOf(item["item_type"])
	}
	switch typ {
	case "agent_message", "assistant_message", "message":
		if s := strOf(item["text"]); s != "" {
			return s
		}
		return collectText(item["content"])
	}
	return ""
}

// failureOf 从事件里取失败原因（error / turn.failed / item error）。
func failureOf(obj map[string]any) string {
	typ := strings.ToLower(strOf(obj["type"]))
	if typ == "error" || typ == "turn.failed" || typ == "stream_error" ||
		strings.Contains(typ, "failed") {
		if s := strOf(obj["message"]); s != "" {
			return s
		}
		if s := strOf(obj["error"]); s != "" {
			return s
		}
		if errObj := asMap(obj["error"]); errObj != nil {
			if s := strOf(errObj["message"]); s != "" {
				return s
			}
		}
	}
	if item := asMap(obj["item"]); item != nil && strings.Contains(strings.ToLower(strOf(item["type"])), "error") {
		if s := strOf(item["message"]); s != "" {
			return s
		}
	}
	return ""
}

// usageOf 从事件里解析 token 用量；有键但数值全零 ⇒ 返回 false（「声称有
// 用量但给不出数」按 unknown 处理，不补零）。
func usageOf(obj map[string]any) (Usage, bool) {
	if _, ok := obj["total_cost_usd"]; ok {
		return Usage{}, false // 只有费用、没有 token 数：不冒充 token 用量
	}
	for _, key := range []string{"usage", "token_usage", "tokenUsage"} {
		usage := asMap(obj[key])
		if usage == nil {
			continue
		}
		var u Usage
		found := false
		for _, k := range []string{"input_tokens", "inputTokens", "prompt_tokens"} {
			if n, ok := convert.AnyToInt64OK(usage[k]); ok {
				u.PromptTokens = n
				found = true
			}
		}
		for _, k := range []string{"output_tokens", "outputTokens", "completion_tokens"} {
			if n, ok := convert.AnyToInt64OK(usage[k]); ok {
				u.CompletionTokens = n
				found = true
			}
		}
		for _, k := range []string{"total_tokens", "totalTokens"} {
			if n, ok := convert.AnyToInt64OK(usage[k]); ok {
				u.TotalTokens = n
				found = true
			}
		}
		if !found {
			return Usage{}, false
		}
		if u.TotalTokens == 0 {
			u.TotalTokens = u.PromptTokens + u.CompletionTokens
		}
		return u, true
	}
	return Usage{}, false
}

// collectText 把 response.output / content 这类嵌套结构里的文本拼起来。
func collectText(v any) string {
	items, ok := v.([]any)
	if !ok {
		return strOf(v)
	}
	var b strings.Builder
	for _, item := range items {
		switch t := item.(type) {
		case string:
			b.WriteString(t)
		case map[string]any:
			if text := strOf(t["text"]); text != "" {
				b.WriteString(text)
				continue
			}
			if content := t["content"]; content != nil {
				b.WriteString(collectText(content))
			}
		}
	}
	return b.String()
}

func asMap(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

func strOf(v any) string {
	s, _ := v.(string)
	return s
}

// truncateSample 截断不可解析的 JSONL 行（留样本给人看），切点对齐码点
// 边界——坏行里常混中文，按字节切会腰斩出非法 UTF-8（对齐 oekit/pkg#419
// 判词；stringx.TruncBytes 单源）。
func truncateSample(s string) string {
	const maxSample = 200
	if len(s) <= maxSample {
		return s
	}
	out, _ := stringx.TruncBytes(s, maxSample)
	return out + "…"
}
