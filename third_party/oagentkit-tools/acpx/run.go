package acpx

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"syscall"

	"github.com/oagentkit/textx/textutil"
	"github.com/oekit/pkg/jsonrepair"
	pkgprocx "github.com/oekit/pkg/procx"
)

// runCLI 适配器统一执行骨架：validate → 进程组执行（procx：环境白名单 +
// timeout + stdout 限容/按行拆分单源）。各适配器只负责 argv 构造与事件流解析。
// stderr 一并透传（RunResult.Stderr 的排障通道——此前整条丢弃）。
//
// 结构化出口（tools#178）：走 pkgprocx.RunDetailed，截断事实以
// RunResult.StdoutTruncated 结构化字段透出（procx v0.12.6 起，procx#92）——
// fail-closed 截断守门（tools#94）此前 `strings.Contains("（stdout 超过")` +
// `HasSuffix("已截断）")` 匹配 procx 的**人读文案**，文案一改即静默失效（已关
// 的 P1 洞原样回归）、CLI 自身输出恰以该短语收尾即误判（拿文案当协议）。
func runCLI(ctx context.Context, req RunRequest, argv []string, onLine func(string)) (pkgprocx.RunResult, error) {
	if err := req.validate(); err != nil {
		return pkgprocx.RunResult{ExitCode: -1}, err
	}
	// agentEnvKeys CLI agent 执行域的配置目录键（procx 收敛后从基础白名单移出，
	// 由本适配层统一声明——五个 CLI 适配器共用 runCLI 单咽喉，清单只写这一处）。
	envExtras := []string{"CLAUDE_CONFIG_DIR", "OPENCODE_CONFIG", "XDG_CONFIG_HOME", "XDG_DATA_HOME"}
	return pkgprocx.RunDetailed(ctx, pkgprocx.RunRequest{
		Argv: argv, Dir: req.WorkDir, Env: append(envExtras, req.Env...), Timeout: req.Timeout, OnLine: onLine,
		Executor: req.Executor,
	})
}

// stderrTail 子进程 stderr 尾巴（≤400 rune，rune 对齐）。错误路径 procx 已把
// 尾巴嵌进 error 文本，这里服务结果面（RunResult.Stderr）的 transcript 排障。
func stderrTail(stderr string) string {
	if stderr == "" {
		return ""
	}
	return textutil.TruncEllipsis(strings.TrimRight(stderr, "\n"), 400)
}

// isInterruptedExec 中断类执行错判定（tools#46）：超时（pkgprocx.ErrTimeout）、
// 调用方取消（pkgprocx.ErrCanceled）或子进程被信号杀死（外部 kill/OOM：
// exec.ExitError 且 wait status 为信号终止）。这类错意味着「没跑完」——与
// 「跑完了但退出码非零」（终态优先路径按协议终态处置）是两类语义：前者拿到的
// 任何文本都只是部分输出，不得代理终态。
func isInterruptedExec(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, pkgprocx.ErrTimeout) || errors.Is(err, pkgprocx.ErrCanceled) {
		return true
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		if ws, ok := ee.Sys().(syscall.WaitStatus); ok {
			return ws.Signaled()
		}
	}
	return false
}

// ---------- 中断路径：已产出文本的保留（tools#46 契约的另一半） ----------

// textAccum 已收到正文的累加器（中断路径的部分正文载体）。
//
// 协议形态有两种：独立消息（kimi/codex：一条消息一段正文）与累积快照
// （部分 CLI 的 text 事件是「到目前为止的全文」）。累加器只做**追加**，
// 不做累积式去重——去重会误伤「后段恰好以前段开头」的独立消息（两段
// 都会丢）。中断路径的原则是宁多不丢：多一段可读，多丢一段是排障断链。
type textAccum struct {
	parts []string
}

// add 追加一段正文（空串忽略）。
func (a *textAccum) add(s string) {
	if s == "" {
		return
	}
	a.parts = append(a.parts, s)
}

// join 按到达顺序拼接（段间换行）；无正文返回空串。
func (a *textAccum) join() string {
	if len(a.parts) == 0 {
		return ""
	}
	return strings.Join(a.parts, "\n")
}

// last 最后一段正文（成功路径的「最终文本」语义：取最后一条消息）。
func (a *textAccum) last() string {
	if len(a.parts) == 0 {
		return ""
	}
	return a.parts[len(a.parts)-1]
}

// interruptedResult 中断路径结果装配（tools#46 同族契约的统一出口）。
//
// 中断（超时/取消/被信号杀死）= 任务没跑完：err 照常上抛（**中断不吞**），
// 同时把**已收到的部分正文**挂到 RunResult（Interrupted=true）——
// 半截文本不得代理终态（不得当成功返回），但更不得被整段丢弃：子进程
// 已经吐出的东西是排障的唯一现场（tools#46 立这条回归时的另一半承诺，
// 此前只有 kimi 一家实现，且只留最后一条 assistant 消息）。
//
// keep 携带不受中断影响的字段（会话 ID/用量等）；可为 nil。
func interruptedResult(text string, res pkgprocx.RunResult, keep *RunResult) *RunResult {
	r := &RunResult{
		Text: text, ExitCode: res.ExitCode, Raw: []byte(res.Stdout),
		Stderr: stderrTail(res.Stderr), Interrupted: true,
	}
	if keep != nil {
		r.SessionID = keep.SessionID
		r.Usage = keep.Usage
	}
	return r
}

// joinPartialText 拼接部分正文的两段（段间换行；前段为空时只取后段）。
func joinPartialText(a, b string) string {
	switch {
	case a == "":
		return b
	case b == "":
		return a
	}
	return a + "\n" + b
}

// partialTextOf 取部分正文载体里的正文（nil 载体 ⇒ 空串）。
func partialTextOf(p *RunResult) string {
	if p == nil {
		return ""
	}
	return p.Text
}

// truncatedTailLine 取 stdout 末尾被截断的行：进程在写一半时被杀 ⇒ 末行无换行。
// 返回 (行, true)；stdout 为空或以换行结尾 ⇒ ("", false)（末行是完整行，不是残行）。
func truncatedTailLine(stdout string) (string, bool) {
	if stdout == "" || strings.HasSuffix(stdout, "\n") {
		return "", false
	}
	i := strings.LastIndexByte(stdout, '\n')
	return stdout[i+1:], true
}

// salvageTruncatedLine 从被截断的事件行里抢救已写出的正文。
//
// key 是正文所在的 JSON 键（kimi "content"；claude/codex/mimo "text"）。
// 抢救口径：定位键 → 取其字符串值的原文 → 去掉尾部被截断的不完整转义 →
// 按 JSON 串解码。解码不了 ⇒ 返回 false（不硬造内容：原始字节仍在 Raw 里，
// 排障面不丢；但宁可不猜也不把半截 JSON 当正文）。
func salvageTruncatedLine(line, key string) (string, bool) {
	needle := `"` + key + `":"`
	i := strings.Index(line, needle)
	if i < 0 {
		return "", false
	}
	body := trimPartialEscape(jsonStringBody(line[i+len(needle):]))
	var s string
	if err := json.Unmarshal([]byte(`"`+body+`"`), &s); err != nil {
		return "", false
	}
	return s, true
}

// jsonStringBody 取 JSON 字符串值的原文部分：遇到未转义的闭合引号即止
// （其后是行内其它字段或垃圾）；串未闭合（被截断）⇒ 返回余下全部。
func jsonStringBody(s string) string {
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\\':
			i++ // 跳过被转义的下一个字节
		case '"':
			return s[:i]
		}
	}
	return s
}

// trimPartialEscape 去掉尾部被截断的不完整转义（落单反斜杠 / 半个 \uXXXX）。
// 留着它 ⇒ JSON 串解码必失败 ⇒ 已写出的正文被连累丢弃。
func trimPartialEscape(s string) string {
	i := len(s)
	for i > 0 && s[i-1] == '\\' {
		i--
	}
	if (len(s)-i)%2 == 1 {
		s = s[:i-1] // 落单的续行反斜杠
	}
	if k := strings.LastIndex(s, `\u`); k >= 0 && len(s)-k < 6 {
		s = s[:k] // 不完整的 \uXXXX 转义
	}
	return s
}

// envelopePartialText 中断路径的部分正文提取（单对象信封协议：gemini/opencode/
// mcode/generic-JSON）。信封能完整解析 ⇒ 取其正文字段；只写了一半 ⇒ 从残行里
// 抢救已写出的片段；都拿不到 ⇒ 空串（Raw 仍保留全部字节，排障面不丢）。
func envelopePartialText(stdout, key string) string {
	if obj := jsonrepair.ExtractObject(stdout); obj != "" {
		var m map[string]json.RawMessage
		if err := json.Unmarshal([]byte(obj), &m); err == nil {
			if raw, ok := m[key]; ok {
				var s string
				if err := json.Unmarshal(raw, &s); err == nil {
					return s
				}
			}
		}
	}
	if tail, ok := truncatedTailLine(stdout); ok {
		if s, ok := salvageTruncatedLine(tail, key); ok {
			return s
		}
	}
	return ""
}

// fallbackResult 全文兜底结果：JSON/事件流不可用时把 stdout 整体当文本。
func fallbackResult(stdout, stderr string, code int) *RunResult {
	return &RunResult{Text: strings.TrimSpace(stdout), ExitCode: code, Raw: []byte(stdout), Stderr: stderrTail(stderr)}
}

// lostTerminalErr 终态丢失守门（tools#83）：stdout 里**存在**协议终态事件
// 形状的行、却没被 OnLine 流识别成终态（hasTerm=false）时如实报错，拒绝把
// 整条事件流原文当「最终回答」成功返回。
//
// truncated 是 procx 的结构化截断事实（RunResult.StdoutTruncated，tools#178）：
// 截断判定面 = 结构化字段而非 noteTruncated 人读文案（文案一改即静默失效、
// CLI 输出恰以该短语收尾即误判——拿文案当协议，procx v0.12.6 起已给结构化
// 出口，本仓迁移）。
//
// 为什么会有这种组合：procx 的 lineWriter 对单行超 maxLineLen（1MB）的行
// 整行丢弃且对调用方零信号（tools#83）——agent 任务产出大文件/长 diff 时
// 终态事件恰好是那一行的形态真实存在（claude 的 result、mimo 的
// step_finish…），OnLine 没见过 ⇒ hasTerm=false ⇒ 走全文兜底，把可达数 MB
// 的 NDJSON 事件流原文当 RunResult.Text 交给消费方。协议解析漂移（CLI 版本
// 升级改了终态形状）是同一组合的另一来源。
//
// 处置取「宁误报不静默给垃圾」：终态形状就在 stdout 里而我们没认出来，说明
// 流水线有未知故障——报错（错误信息点名两种可能成因）让调用方排障，好于把
// 原始事件流当成功答案注入下游 agent 循环。isTerminalLine 逐行做形状判定
// （各适配器提供自家终态形状的廉价判定），首条命中即返回。
func lostTerminalErr(who, stdout string, truncated, hasTerm bool, isTerminalLine func(string) bool) error {
	if hasTerm || isTerminalLine == nil {
		return nil
	}
	// 截断守门（tools#94）：procx cappedBuffer 只保 stdout 前 8MB，超出部分
	// 连同终端行一起被静默丢弃——「无终态 + 截断事实在场」= 终端行大概率已
	// 随截断被丢，在残缺 stdout 里找不到终态形状是必然而非异常。fail-closed：
	// 拒绝把残缺事件流当成功回答兜底。
	if truncated {
		return fmt.Errorf("acpx: %s stdout 触发截断上限且未见协议终态——终端行大概率已随截断被丢弃，拒绝把残缺事件流当最终回答兜底（tools#94）", who)
	}
	for len(stdout) > 0 {
		line := stdout
		if i := strings.IndexByte(stdout, '\n'); i >= 0 {
			line, stdout = stdout[:i], stdout[i+1:]
		} else {
			stdout = ""
		}
		if isTerminalLine(line) {
			return fmt.Errorf("acpx: %s 事件流含终态事件形状但未被识别为终态（可能单行超 1MB 上限被丢弃，或 CLI 版本协议漂移）——宁误报不静默，拒绝把事件流原文当最终回答兜底", who)
		}
	}
	return nil
}

// contentLineErr 正文行对账守门（tools#105）：codex/kimi 的正文来源行不是协议
// 终态（是数据行，每条都进 lastText）——「OnLine 识别的条数」与「stdout 里现存
// 的同形状条数」对不上 ⇒ 有行被 lineWriter 整行丢弃（>1MB，tools#83 机制），
// 手里的最后一条可能是陈旧断片；截断事实在场（tools#94，结构化字段
// StdoutTruncated——tools#178）时流尾被剪、对账本身不可证。两条都 fail-closed：
// 拒绝把部分文本当最终回答成功返回——吐过部分文本的跑曾借「text 非空即返回」
// 绕过终态/截断守门（#105 残留面，#83 只在空文本时接管）。seen 须与
// isContentLine 同判据计数（OnLine 实际识别的条数）。
func contentLineErr(who, stdout string, truncated bool, seen int, isContentLine func(string) bool) error {
	if truncated {
		return fmt.Errorf("acpx: %s stdout 触发截断上限——正文行可能已随截断丢失，拒绝把部分文本当最终回答兜底（tools#94/#105）", who)
	}
	n := 0
	for len(stdout) > 0 {
		line := stdout
		if i := strings.IndexByte(stdout, '\n'); i >= 0 {
			line, stdout = stdout[:i], stdout[i+1:]
		} else {
			stdout = ""
		}
		if isContentLine(line) {
			n++
		}
	}
	if n > seen {
		return fmt.Errorf("acpx: %s 事件流含 %d 条正文形状的行、仅识别 %d 条（单行超 1MB 上限被整行丢弃）——宁误报不静默，拒绝把陈旧断片当最终回答兜底（tools#105）", who, n, seen)
	}
	return nil
}

// parseJSONOut 容错解析 agent 的 JSON 输出：平衡括号感知地截取首个 JSON 对象
// （日志混入/尾随噪音均可容忍）后 Unmarshal。失败时调用方走 fallbackResult。
func parseJSONOut(stdout string, out any) error {
	candidate := jsonrepair.ExtractObject(stdout)
	if candidate == "" {
		candidate = stdout
	}
	return json.Unmarshal([]byte(candidate), out)
}

// streamError 事件流失败的统一收尾：exit=0 但流内含 error/abort 时如实报错——
// 部分失败形态（配额耗尽/模型不支持/中止）进程退出码仍为 0，不得因恰好收到
// 部分文本而当成功返回（2026-09 huginn 实弹教训）。detail 为空 = 无失败。
func streamError(who, kind, detail string) error {
	if detail == "" {
		return nil
	}
	return fmt.Errorf("acpx: %s %s: %s", who, kind, detail)
}

// envelopeOut 通用 JSON 信封输出（{"text","sessionID","tokens","error"}）。
type envelopeOut struct {
	Text      string `json:"text"`
	SessionID string `json:"sessionID"`
	// Error 信封错误（"error":null 或缺省 = 无失败）。字符串与 {"message":...}
	// 两种形态都收——各家 CLI 约定不一（opencode 实测形态待真机核实，宽容解析）。
	Error  json.RawMessage `json:"error"`
	Tokens *struct {
		Input  int `json:"input"`
		Output int `json:"output"`
	} `json:"tokens"`
}

// envelopeErrMsg 信封错误文案提取：null/空 = 无失败；字符串直取；
// 对象取 message（无 message 键或为空 → 回退原文——tools#127：任何 JSON
// 对象 Unmarshal 进单字段 struct 都成功，「其余形态回退原文」曾对对象形态
// 结构性不可达，{"code":500,"msg":"..."} 这类 message 键名不同的信封被吞成
// 无失败，错误经全文兜底变成「成功」的垃圾正文）。
func envelopeErrMsg(raw json.RawMessage) string {
	s := strings.TrimSpace(string(raw))
	if s == "" || s == "null" {
		return ""
	}
	var str string
	if err := json.Unmarshal(raw, &str); err == nil {
		return strings.TrimSpace(str)
	}
	var obj struct {
		Message string `json:"message"`
	}
	if err := json.Unmarshal(raw, &obj); err == nil {
		if msg := strings.TrimSpace(obj.Message); msg != "" {
			return msg
		}
		return s // 对象但无 message 键/为空：回退原文（原文非空，失败可见）
	}
	return s
}

// envelopeHasError 信封错误存在判定（tools#110）：error 键存在即失败，
// null/缺省 = 无失败。文案与存在性分开判——对象**没有 message 键**的形态
// （{"error":{"code":429,"status":"RESOURCE_EXHAUSTED"}}）按「有失败、无文案」
// 处理，调取方须以原文兜文案，不得因文案空而把失败当成功（gemini 侧曾据此
// 把错误信封吞成空响应触发全文兜底）。
func envelopeHasError(raw json.RawMessage) bool {
	s := strings.TrimSpace(string(raw))
	return s != "" && s != "null"
}

// envelopeFallbackErrMsg 兜底前的 error 形态复查（tools#110）：主结构解析失败
// 但 stdout 里的 JSON 含 error 信封时，不得把错误原文当最终回答兜底。只取
// error 键宽松重析（RawMessage 收一切形态）——主解析的失败常是**其它字段**
// 的形态漂移（response/stats 类型变了），error 在场的事实不随它失效。重析
// 仍失败或 error 缺席返回空串（允许兜底）。
func envelopeFallbackErrMsg(stdout string) string {
	var errOnly struct {
		Error json.RawMessage `json:"error"`
	}
	if err := parseJSONOut(stdout, &errOnly); err != nil {
		return ""
	}
	if !envelopeHasError(errOnly.Error) {
		return ""
	}
	if msg := envelopeErrMsg(errOnly.Error); msg != "" {
		return msg
	}
	return strings.TrimSpace(string(errOnly.Error))
}

// envelopeResult 信封结果装配：信封 error 如实上抛（部分错误形态 exit 仍为 0，
// 只能从信封识别——与 mimo/gemini 同纪律，曾把错误信封解析成功后以空 text
// 触发全文兜底当成功返回）；解析失败或 text 为空时全文兜底（版本差异/日志混入）。
func envelopeResult(req RunRequest, who, stdout, stderr string, code int) (*RunResult, error) {
	var out envelopeOut
	if err := parseJSONOut(stdout, &out); err != nil {
		return fallbackResult(stdout, stderr, code), nil
	}
	if msg := envelopeErrMsg(out.Error); msg != "" {
		emitError(req, msg, stdout)
		return nil, streamError(who, "运行错误", msg)
	}
	if out.Text == "" {
		return fallbackResult(stdout, stderr, code), nil
	}
	r := &RunResult{Text: out.Text, SessionID: out.SessionID, ExitCode: code, Raw: []byte(stdout), Stderr: stderrTail(stderr)}
	if out.Tokens != nil {
		r.Usage = Usage{InputTokens: out.Tokens.Input, OutputTokens: out.Tokens.Output}
	}
	return r, nil
}

// tokenPair 事件流 usage 的 input/output token 对（claude/codex 同一 JSON 形态；
// mimo/opencode 键名不同，各自内联）。
type tokenPair struct {
	InputTokens  int `json:"input_tokens"`
	OutputTokens int `json:"output_tokens"`
}

// emit 流式事件的 nil 安全发送（回调在 stdout 读取 goroutine 中同步执行，
// 不得阻塞/panic——见 RunRequest.OnEvent 契约）。emitText/emitError 是其
// 常用形态的便捷包装；thinking/tool_call 等事件直接构造 Event 后经 emit 发送。
func emit(req RunRequest, ev Event) {
	if req.OnEvent != nil {
		req.OnEvent(ev)
	}
}

// emitText 流式文本事件的 nil 安全发送。
func emitText(req RunRequest, text, line string) {
	emit(req, Event{Type: EventText, Text: text, Raw: json.RawMessage(line)})
}

// emitError 流式错误事件的 nil 安全发送。各适配器对运行期 error 事件
// 全量转发（transcript 可排障——此前只转 text，纯错误跑 transcript 0 字节）。
func emitError(req RunRequest, text, line string) {
	emit(req, Event{Type: EventError, Text: text, Raw: json.RawMessage(line)})
}

// finalizeStream 事件流适配器统一的三段式收尾骨架（claude/pi/mimo 等 JSONL
// 流共用——各家手写曾反复漂移：终态优先漏迁移、空文本终态被当空壳触发兜底）：
//  1. 执行错（超时/信号/非零退出）且终态已到达 → 终态优先：agent 正常完成但
//     进程退出码非零时以结果为准；终态到达即权威，文本可为空（空文本终态
//     ≠ 空壳，不得退回 stdout 全文兜底把事件流原文当正文）
//  2. exit=0 但流内 error/abort → 如实报错：部分失败不得因恰好收到部分文本
//     而当成功返回（2026-09 huginn 实弹教训）
//  3. 终态 → 返回；无终态 → stdout 全文兜底（版本差异/日志混入/流尾截断）
//
// term 由调用方在协议终态事件到达时装配；hasTerm=false 时 term 被忽略。
// streamErr 为流内失败（streamError 产物），nil = 无失败。
func finalizeStream(stdout, stderr string, code int, execErr error, term *RunResult, hasTerm bool, streamErr error, partial *RunResult) (*RunResult, error) {
	if execErr != nil {
		if hasTerm && term != nil {
			term.ExitCode = code
			term.Raw = []byte(stdout)
			term.Stderr = stderrTail(stderr)
			return term, nil
		}
		if isInterruptedExec(execErr) {
			// 中断且无终态：已收到的部分正文挂 RunResult（Interrupted=true），
			// err 照常上抛——中断不吞；半截文本不得代理终态，但不得被丢弃
			//（此前此处直接 return nil, execErr：部分正文连同 Raw 一起蒸发，
			// 宿主无从知道「跑到哪一步了」）。
			return interruptedResult(partialTextOf(partial),
				pkgprocx.RunResult{Stdout: stdout, Stderr: stderr, ExitCode: code}, partial), execErr
		}
		return nil, execErr
	}
	if streamErr != nil {
		return nil, streamErr
	}
	if hasTerm && term != nil {
		term.ExitCode = code
		term.Raw = []byte(stdout)
		term.Stderr = stderrTail(stderr)
		return term, nil
	}
	// 会话 ID 与终态正交（来自 session/init 事件）：无终态兜底时仍保留，
	// 调用方拿它续聊不受输出格式异常影响
	r := fallbackResult(stdout, stderr, code)
	if term != nil {
		r.SessionID = term.SessionID
	}
	return r, nil
}
