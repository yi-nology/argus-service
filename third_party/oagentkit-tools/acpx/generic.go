package acpx

import (
	"context"
	"fmt"
	"strings"
)

// 编译期断言。
var _ Agent = (*GenericAgent)(nil)

// ---------- GenericAgent（任意 CLI 的通用出口） ----------

// GenericAgent 通用 CLI agent：以显式 argv 模板驱动任意 agent。
// 模板占位符：{prompt}（原样单参传入，无 shell 注入面）、{model}、{session}。
// flag+占位符是**条件单元**：{model}/{session} 缺值时整体移除——连带移除紧邻的
// 前一个以 "-" 开头的参数（如 ["run","--model","{model}"] 在无 Model 时展开为
// ["run"]，绝不产生吞掉后续位置参数的悬空 flag）。
// IsJSON=true 时按 {"text","sessionID","tokens":{"input","output"}} 解析输出。
//
// 用途：CLI 参数协议未稳定或私有 agent 的快速接入；协议稳定后应收敛为
// 专用适配器（mcode 于 2026-10-04 收敛为 Mcode，Minimax 预设随之移除）。
type GenericAgent struct {
	AgentName string   // agent 标识（Name() 返回值）
	Argv      []string // argv 模板
	IsJSON    bool
}

// NewGenericAgent 创建通用适配器。
func NewGenericAgent(name string, argv []string, isJSON bool) *GenericAgent {
	return &GenericAgent{AgentName: name, Argv: argv, IsJSON: isJSON}
}

// NewDsh dsh（DeepSeek Harness）预设：headless profile 单任务出口——
// `dsh --profile headless "<task>"` 打印最终 assistant 消息后退出（2026-09-28
// 本机真实 CLI 核实：stdout 即最终答复、exit 0；无 JSON/会话/模型参数面）。
func NewDsh() *GenericAgent {
	return NewGenericAgent("dsh", []string{"dsh", "--profile", "headless", "{prompt}"}, false)
}

func (g *GenericAgent) Name() string {
	if g.AgentName != "" {
		return g.AgentName
	}
	return "generic"
}

// Capabilities 由 argv 模板推导：含 {model} 占位 → 支持 Model，含 {session} →
// 支持 Session；模板机制无法表达轮数/工具白名单/沙箱，一律不支持。
func (g *GenericAgent) Capabilities() Capability {
	var caps Capability
	for _, a := range g.Argv {
		switch a {
		case "{model}":
			caps.Model = true
		case "{session}":
			caps.Session = true
		}
	}
	return caps
}

// Run 执行通用 CLI agent。
func (g *GenericAgent) Run(ctx context.Context, req RunRequest) (*RunResult, error) {
	if err := validateTemplate(g.Argv); err != nil {
		return nil, err
	}
	var argv []string
	for _, a := range g.Argv {
		switch a {
		case "{prompt}":
			argv = append(argv, promptArg(req.Prompt))
		case "{model}":
			if req.Model == "" {
				argv = dropFlagPair(argv)
				continue
			}
			argv = append(argv, req.Model)
		case "{session}":
			if req.SessionID == "" {
				argv = dropFlagPair(argv)
				continue
			}
			argv = append(argv, req.SessionID)
		default:
			argv = append(argv, a)
		}
	}
	res, err := runCLI(ctx, req, argv, nil)
	stdout, stderr, code := res.Stdout, res.Stderr, res.ExitCode
	if err != nil {
		if isInterruptedExec(err) {
			// 中断：已写出的字节全部保留（Raw）；非 JSON 协议（stdout 即正文）
			//⇒ 残缺 stdout 直接作部分正文，JSON 协议 ⇒ 从残信封里抢救片段。
			//Text 挂 Interrupted=true，err 照常上抛——中断不吞、文本不丢。
			partial := envelopePartialText(stdout, "text")
			if !g.IsJSON {
				partial = strings.TrimSpace(stdout)
			}
			return interruptedResult(partial, res, nil), err
		}
		return nil, err
	}
	if !g.IsJSON {
		return fallbackResult(stdout, stderr, code), nil
	}
	return envelopeResult(req, g.Name(), stdout, stderr, code)
}

// validateTemplate 模板合法性（fail-fast，配置错误在首跑前暴露）：占位符必须
// 独占一个参数位——"--model={model}" 这类内联形态不会被展开、Capabilities 也
// 推导不到，会以字面量泄漏进 argv 静默错跑（收口轮修）；且模板**恰含一个**
// 独占参数位的 {prompt}（tools#126）：漏写任务载体时 prompt 从不进 argv，
// 而 RunRequest.validate 强制 Prompt 非空——API 契约上的必达输入被模板静默
// 丢弃，运行照常「成功」返回 CLI 固定输出，与本仓「请求了即须兑现，拒绝
// 静默降级」的纪律相悖。多写同样错（首个吞 prompt、其余收空串），一并拦下。
func validateTemplate(argv []string) error {
	promptCount := 0
	for _, a := range argv {
		for _, ph := range []string{"{prompt}", "{model}", "{session}"} {
			if a != ph && strings.Contains(a, ph) {
				return fmt.Errorf("acpx: 模板参数 %q 内联占位符 %s（占位符须独占参数位，如 \"--model\", \"{model}\")", a, ph)
			}
		}
		if a == "{prompt}" {
			promptCount++
		}
	}
	if promptCount != 1 {
		return fmt.Errorf("acpx: 模板须恰含一个 {prompt} 占位符（实得 %d）——任务载体缺失时 prompt 被静默丢弃，RunRequest 的 Prompt 是必达输入", promptCount)
	}
	return nil
}

// dropFlagPair 占位符缺值时连带移除紧邻的 flag 参数：模板中 "--model {model}"
// 是一对条件单元，只删值留 flag 会产生悬空 flag 吞掉后续位置参数（prompt）。
func dropFlagPair(argv []string) []string {
	if len(argv) > 0 && strings.HasPrefix(argv[len(argv)-1], "-") {
		return argv[:len(argv)-1]
	}
	return argv
}
