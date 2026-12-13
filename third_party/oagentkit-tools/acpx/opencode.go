package acpx

import (
	"context"
)

// 编译期断言。
var _ Agent = (*OpenCode)(nil)

// ---------- OpenCode ----------

// OpenCode opencode 适配器（`opencode run --json`）。
type OpenCode struct {
	Bin string // 默认 "opencode"
}

// NewOpenCode 创建 opencode 适配器。
func NewOpenCode() *OpenCode { return &OpenCode{Bin: "opencode"} }

func (c *OpenCode) Name() string { return "opencode" }

// Capabilities 支持 Model/Session（-m / --session）；沙箱/轮数/工具白名单无对应参数。
func (c *OpenCode) Capabilities() Capability {
	return Capability{Model: true, Session: true}
}

// Run 执行 opencode run 任务（--session 续聊、-m provider/model）。
func (c *OpenCode) Run(ctx context.Context, req RunRequest) (*RunResult, error) {
	argv := []string{c.Bin, "run", promptArg(req.Prompt), "--json"}
	if req.Model != "" {
		argv = append(argv, "-m", req.Model)
	}
	if req.SessionID != "" {
		argv = append(argv, "--session", req.SessionID)
	}

	res, err := runCLI(ctx, req, argv, nil)
	stdout, stderr, code := res.Stdout, res.Stderr, res.ExitCode
	if err != nil {
		if isInterruptedExec(err) {
			// 中断：已写出的字节全部保留（Raw），能从残信封里提取到的正文
			//挂 Text（Interrupted=true），err 照常上抛——中断不吞、文本不丢。
			return interruptedResult(envelopePartialText(stdout, "text"), res, nil), err
		}
		return nil, err
	}
	return envelopeResult(req, "opencode", stdout, stderr, code)
}
