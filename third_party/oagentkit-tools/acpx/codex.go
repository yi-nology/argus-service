package acpx

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	pkgprocx "github.com/oekit/pkg/procx"

	"github.com/oagentkit/tools/acpx/codexparse"
)

// 编译期断言。
var _ Agent = (*Codex)(nil)

// ---------- Codex ----------

// Codex OpenAI Codex CLI 适配器（`codex exec --json --output-last-message <file>`）。
type Codex struct {
	Bin string // 默认 "codex"
}

// NewCodex 创建 Codex 适配器。
func NewCodex() *Codex { return &Codex{Bin: "codex"} }

func (c *Codex) Name() string { return "codex" }

// Capabilities 支持 Model/Sandbox（-m / --sandbox）；exec 无续聊、轮数与工具白名单无对应参数。
func (c *Codex) Capabilities() Capability {
	return Capability{Model: true, Sandbox: true}
}

// Run 执行 Codex exec 任务。
// 最终文本优先取 --output-last-message 文件（官方保证的最终消息），事件流兜底。
func (c *Codex) Run(ctx context.Context, req RunRequest) (*RunResult, error) {
	lastMsg, cleanup, err := tempFile("acpx-codex-last-*")
	if err != nil {
		return nil, err
	}
	defer cleanup()
	st := &codexStream{req: req, lastMsg: lastMsg}
	res, err := runCLI(ctx, req, c.buildArgv(req, lastMsg), st.handleLine)
	return st.finalize(res, err)
}

// buildArgv 构造 codex CLI 参数（协议面固定：exec --json --output-last-message；argv 语义不改）。
//
// fork 自修（argus headless 实弹 2026-12-15）：codex 0.174 的 exec 在非交互
// 下撞 approval 交互门会 exit 1（建议 `--config approval_policy="never"`），
// 非受信目录（diff-only 无 workcopy）会被 trust 检查拒之门外——两处都是
// 交互式 UX 门，不是安全边界（安全语义在 --sandbox 与调用方的执行判据）。
// headless 语义由驱动补齐：approval 恒 never + 跳过 git 信任检查。
func (c *Codex) buildArgv(req RunRequest, lastMsg string) []string {
	argv := []string{c.Bin, "exec", promptArg(req.Prompt), "--json", "--output-last-message", lastMsg,
		"--skip-git-repo-check", "-c", `approval_policy="never"`}
	if req.Model != "" {
		argv = append(argv, "-m", req.Model)
	}
	if req.WorkDir != "" {
		argv = append(argv, "-C", req.WorkDir)
	}
	if v, ok := mapSandbox(req.Sandbox, "read-only", "workspace-write", "danger-full-access"); ok {
		argv = append(argv, "--sandbox", v)
	}
	return argv
}

// codexStream 事件流解析状态（handleLine 在 stdout 读取 goroutine 中同步执行）。
type codexStream struct {
	req      RunRequest
	lastMsg  string
	lastText string
	texts    textAccum // assistant_message 正文（中断路径的部分正文载体）
	usage    Usage
	errMsg   string
	session  string // 事件流里捕获的会话/线程标识（tools#225：多键名判据单源 codexparse）
	msgSeen  int    // 识别到的 assistant_message 行数（tools#105 对账基准，与 codexTerminalLine 同判据）
}

// handleLine 单行 JSONL 事件解析（非事件行忽略）。
//
// 协议判定单源 codexparse（tools#225）：会话多键名捕获、失败事件加宽
// （error / turn.failed / stream_error / 含 failed 的类型——此前只认裸
// error，turn.failed 的跑会被静默放行）、用量别名归一（snake/camel/
// prompt/completion 变体都认）。assistant_message 的 emit/msgSeen 判据
// 保持 typed 窄路径不变——tools#105 的条数对账与 codexTerminalLine 严格
// 同判据，改宽会破坏对账（transcript 转发语义与全量扫描的消费政策分立，
// 见 codexparse 包文档）。
func (s *codexStream) handleLine(line string) {
	fact := codexparse.ScanLine(line)
	if fact.BadLine != "" {
		return
	}
	if fact.Session != "" && s.session == "" {
		s.session = fact.Session
	}
	if fact.Failure != "" {
		// 运行期错误全量转发（transcript 可排障）并记录——codex 部分错误形态
		// exit 仍为 0，结束时如实报错（与 mimo/gemini 同纪律）
		s.errMsg = fact.Failure
		emitError(s.req, fact.Failure, line)
	}
	var ev codexEvent
	if err := json.Unmarshal([]byte(strings.TrimSpace(line)), &ev); err != nil {
		return
	}
	if ev.Type == "item.completed" && ev.Item != nil && ev.Item.ItemType == "assistant_message" {
		// 计数与 codexTerminalLine 严格同判据（空 text 的消息行也计入），
		// 条数对账才严丝合缝（tools#105）
		s.msgSeen++
		if ev.Item.Text != "" {
			s.lastText = ev.Item.Text
			s.texts.add(ev.Item.Text) // 中断路径的部分正文（此前只留最后一条）
			emitText(s.req, ev.Item.Text, line)
		}
	}
	if ev.Type == "turn.completed" && fact.HasUsage {
		// 多轮任务逐轮累加（与 mimo 适配器一致，只取最后一轮会少计）；
		// 别名归一随单源生效（prompt_tokens 等变体此前会被漏计）
		s.usage.InputTokens += int(fact.Usage.PromptTokens)
		s.usage.OutputTokens += int(fact.Usage.CompletionTokens)
	}
}

// finalize 收尾装配：output-last-message 优先（官方保证的最终消息，在场即权威）、
// 事件流 lastText 兜底；错误如实上抛。文件缺席时 lastText 先过正文行对账守门
// （tools#83/#94/#105，截断判定面 = StdoutTruncated 结构化字段，tools#178）再兜底。
func (s *codexStream) finalize(res pkgprocx.RunResult, err error) (*RunResult, error) {
	if err != nil {
		// 与 claude 族一致：output-last-message 已有最终消息（agent 正常完成但
		// 退出码非零）时以结果为准
		if text := readFileTrim(s.lastMsg); text != "" {
			return &RunResult{Text: text, SessionID: s.session, Usage: s.usage, ExitCode: res.ExitCode, Raw: []byte(res.Stdout), Stderr: stderrTail(res.Stderr)}, nil
		}
		if isInterruptedExec(err) {
			// 中断且无终态文件：事件流里已收到的 assistant 消息挂 RunResult
			//（Interrupted=true），err 照常上抛——中断不吞、已产出的文本不丢。
			return interruptedResult(s.texts.join(), res, &RunResult{SessionID: s.session, Usage: s.usage}), err
		}
		// fork 自修（argus headless 实弹 2026-12-15）：exit≠0 且事件流已带
		// 结构化失败（配额耗尽/限流等）时，procx 的 exit-status 尾巴不具行动
		// 信息——真因并入错误链上抛（原 err 保底，超时/取消哨兵 errors.Is 不破）。
		if serr := streamError("codex", "运行错误", s.errMsg); serr != nil {
			return nil, errors.Join(serr, err)
		}
		return nil, err
	}
	// 有错如实报错（对齐 mimo 纪律及其回归测试）：exit=0 但事件流含 error 的
	// 部分输出跑（配额耗尽/流中断后吐了些文本）不得当成功——lastText 条件
	// 曾让这类跑静默丢错
	if err := streamError("codex", "运行错误", s.errMsg); err != nil {
		return nil, err
	}
	text := readFileTrim(s.lastMsg)
	if text == "" {
		// 终态/截断守门（tools#83/#94/#105）：官方 last-message 文件缺席时，
		// lastText 无论是否非空都要过守门——吐过部分文本的跑曾借「text 非空
		// 即返回」绕过守门（#105 残留面）。对账（assistant_message 行数 vs
		// 识别数）对不上 = 有行被丢，手里的 lastText 是陈旧断片；截断事实在场
		// = 流尾被剪、对账不可证。都 fail-closed；对齐且无截断时保留 lastText
		// 宽容路径（旧版本/写文件失败的场景）。
		if lost := contentLineErr("codex", res.Stdout, res.StdoutTruncated, s.msgSeen, codexTerminalLine); lost != nil {
			return nil, lost
		}
		text = s.lastText
	}
	return &RunResult{Text: text, SessionID: s.session, Usage: s.usage, ExitCode: res.ExitCode, Raw: []byte(res.Stdout), Stderr: stderrTail(res.Stderr)}, nil
}

// codexTerminalLine 正文形状判定（tools#83 守门用）：assistant_message 的
// item.completed 事件行（与 handleLine 的取文判据同款）。
func codexTerminalLine(line string) bool {
	var probe struct {
		Type string `json:"type"`
		Item *struct {
			ItemType string `json:"item_type"`
		} `json:"item"`
	}
	if err := json.Unmarshal([]byte(line), &probe); err != nil {
		return false
	}
	return probe.Type == "item.completed" && probe.Item != nil && probe.Item.ItemType == "assistant_message"
}

type codexEvent struct {
	Type    string `json:"type"`
	Message string `json:"message"` // error 事件详情
	Item    *struct {
		ItemType string `json:"item_type"`
		Text     string `json:"text"`
	} `json:"item"`
	Usage *tokenPair `json:"usage"`
}
