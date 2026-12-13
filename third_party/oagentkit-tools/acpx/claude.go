package acpx

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	pkgprocx "github.com/oekit/pkg/procx"
)

// 编译期断言。
var _ Agent = (*ClaudeCode)(nil)

// ---------- Claude Code / ZCode（同族协议） ----------

// ClaudeCode Claude Code 适配器（headless：`claude -p --output-format stream-json`）。
type ClaudeCode struct {
	Bin string // 默认 "claude"
	namedAgent
}

// NewClaudeCode 创建 Claude Code 适配器。
func NewClaudeCode() *ClaudeCode {
	return &ClaudeCode{Bin: "claude", namedAgent: namedAgent{name: "claude", fallback: "claude"}}
}

// NewZCode 创建 ZCode 适配器（CLI 参数协议与 Claude Code 同族）。
func NewZCode() *ClaudeCode {
	return &ClaudeCode{Bin: "zcode", namedAgent: namedAgent{name: "zcode", fallback: "claude"}}
}

// Capabilities 全量支持：--model / --resume / --max-turns / --allowedTools / --permission-mode。
func (c *ClaudeCode) Capabilities() Capability {
	return Capability{Model: true, Session: true, MaxTurns: true, AllowedTools: true, Sandbox: true}
}

// Run 执行 headless 任务（stream-json NDJSON 事件流解析）。
func (c *ClaudeCode) Run(ctx context.Context, req RunRequest) (*RunResult, error) {
	st := &claudeStream{req: req}
	res, err := runCLI(ctx, req, c.buildArgv(req), st.handleLine)
	return st.finalize(res, err)
}

// buildArgv 构造 claude 族 CLI 参数（协议面固定：-p + stream-json 事件流）。
func (c *ClaudeCode) buildArgv(req RunRequest) []string {
	argv := []string{c.exec(c.Bin), "-p", promptArg(req.Prompt), "--output-format", "stream-json", "--verbose"}
	if req.Model != "" {
		argv = append(argv, "--model", req.Model)
	}
	if req.SessionID != "" {
		argv = append(argv, "--resume", req.SessionID)
	}
	if req.MaxTurns > 0 {
		argv = append(argv, "--max-turns", fmt.Sprint(req.MaxTurns))
	}
	if len(req.AllowedTools) > 0 {
		// claude 族语义：空格分隔的单参数。工具名本身含空格会静默变形——
		// 调用方需保证名字合法（工具名规范不含空格）
		argv = append(argv, "--allowedTools", strings.Join(req.AllowedTools, " "))
	}
	if v, ok := mapSandbox(req.Sandbox, "plan", "acceptEdits", "bypassPermissions"); ok {
		argv = append(argv, "--permission-mode", v)
	}
	return argv
}

// claudeStream 事件流解析状态（handleLine 在 stdout 读取 goroutine 中同步执行）。
type claudeStream struct {
	req       RunRequest
	result    *RunResult
	sawResult bool      // result 事件是否到达（init-only 空壳不具备终态语义）
	errMsg    string    // is_error result 的详情文本（tools#82：装配 streamErr 上抛）
	texts     textAccum // assistant 文本块（中断路径的部分正文载体）
}

// handleLine 单行 stream-json 事件解析（非事件行忽略）。
func (s *claudeStream) handleLine(line string) {
	var ev claudeEvent
	if err := json.Unmarshal([]byte(line), &ev); err != nil {
		return // 非事件行（警告/日志）忽略
	}
	switch ev.Type {
	case "system":
		if ev.Subtype == "init" && ev.SessionID != "" && (s.result == nil || s.result.SessionID == "") {
			if s.result == nil {
				s.result = &RunResult{}
			}
			s.result.SessionID = ev.SessionID
		}
	case "assistant":
		s.onAssistant(&ev, line)
	case "result":
		s.onResult(&ev, line)
	}
}

// onAssistant assistant 消息：text/thinking/tool_use 三类内容块转发。
func (s *claudeStream) onAssistant(ev *claudeEvent, line string) {
	if ev.Message == nil {
		return
	}
	for _, blk := range ev.Message.Content {
		switch blk.Type {
		case "text":
			s.texts.add(blk.Text) // 中断路径的部分正文（此前只转发事件、不留正文）
			emitText(s.req, blk.Text, line)
		case "thinking":
			emit(s.req, Event{Type: EventThinking, Text: blk.Thinking, Raw: json.RawMessage(line)})
		case "tool_use":
			emit(s.req, Event{Type: EventToolCall, Tool: blk.Name, Raw: json.RawMessage(line)})
		}
	}
}

// onResult 终态事件：结果/用量落状态机并全量转发（is_error → EventError +
// 装配 streamErr 如实上抛）。
func (s *claudeStream) onResult(ev *claudeEvent, line string) {
	s.sawResult = true // 终态事件真的到达过（区分 init-only 空壳）
	r := &RunResult{Text: ev.Result, SessionID: ev.SessionID}
	if ev.Usage != nil {
		r.Usage = Usage{InputTokens: ev.Usage.InputTokens, OutputTokens: ev.Usage.OutputTokens, CostUSD: ev.TotalCostUSD}
	}
	if r.SessionID == "" && s.result != nil {
		r.SessionID = s.result.SessionID
	}
	s.result = r
	// is_error result 全量转发（transcript 可排障）**并**装配 streamErr——
	// 此前只转发事件、成功/失败判定不动，exit=0 的 is_error 跑（配额耗尽/
	// 权限不足）被当成功返回：默认用法（OnEvent=nil）下错误事件通道根本
	// 不存在，错误文案被当最终答案注入下游 agent 循环——正是 run.go
	// streamError 注释自述的 huginn 教训形态（tools#82）。与 codex/mimo
	// 「exit=0 但流内 error 如实报错」同一纪律，对齐其测试钉法。
	// 非 0 退出已有「result 优先」策略（finalizeStream 终态优先段），不受影响。
	if ev.IsError {
		s.errMsg = ev.Result
		if s.errMsg == "" {
			// 空串回退通用文案（tools#94）：CLI 只报 is_error 不带 result 文本时，
			// streamError 空串=无失败的口径会让 OnEvent=nil 消费方零信号
			s.errMsg = "claude 结果事件 is_error=true 但未携带 result 文本"
		}
	}
	typ := EventResult
	if ev.IsError {
		typ = EventError
	}
	emit(s.req, Event{Type: typ, Text: ev.Result, Raw: json.RawMessage(line)})
}

// claudeTerminalLine 终态形状判定（tools#83 守门用）：顶层 type=result 的
// 事件行。整行 JSON 解析后看**顶层**字段——assistant 文本里内嵌的
// {"type":"result"} 字符串不影响判定。
func claudeTerminalLine(line string) bool {
	var probe struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal([]byte(line), &probe); err != nil {
		return false
	}
	return probe.Type == "result"
}

// finalize 收尾装配（三段式骨架）：终态 = result 事件真的到达（init-only
// 空壳不具备终态语义）；终态优先无条件于文本非空（空 result 文本是合法成功
// ——成功语义）；is_error 终态如实报错（tools#82，见 onResult）；无终态时
// 先过终态丢失守门（tools#83）再全文兜底。截断判定面 = RunResult.StdoutTruncated
// 结构化字段（tools#178），不尾缀匹配 procx 截断文案。
func (s *claudeStream) finalize(res pkgprocx.RunResult, err error) (*RunResult, error) {
	// 守门只在无执行错时接管：执行错路径（超时/非零退出）finalizeStream
	// 自会如实上抛，不因终态形状在 stdout 而改写错误语义
	if err == nil {
		if lost := lostTerminalErr("claude", res.Stdout, res.StdoutTruncated, s.sawResult, claudeTerminalLine); lost != nil {
			return nil, lost
		}
	}
	// partial 是中断路径的部分正文载体（assistant 文本块；终态 result 到达
	// 前的全部产出）。中断且无终态时它随 err 上抛（Interrupted=true）——
	// 中断不吞、已产出的文本不丢。
	partial := &RunResult{Text: s.texts.join()}
	if s.result != nil {
		partial.SessionID = s.result.SessionID
	}
	return finalizeStream(res.Stdout, res.Stderr, res.ExitCode, err, s.result, s.sawResult && s.result != nil, streamError("claude", "运行错误", s.errMsg), partial)
}

// claudeEvent stream-json 事件（容错解析：只取需要的字段）。
type claudeEvent struct {
	Type      string `json:"type"`
	Subtype   string `json:"subtype"`
	SessionID string `json:"session_id"`
	Message   *struct {
		Content []struct {
			Type     string `json:"type"`
			Text     string `json:"text"`
			Thinking string `json:"thinking"`
			Name     string `json:"name"`
		} `json:"content"`
	} `json:"message"`
	Result       string     `json:"result"`
	IsError      bool       `json:"is_error"`
	TotalCostUSD float64    `json:"total_cost_usd"`
	Usage        *tokenPair `json:"usage"`
}
