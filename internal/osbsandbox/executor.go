// executor.go —— pkgprocx.Executor 的 OpenSandbox 沙箱实现：把一次外部命令
// （acpx CLI agent 的调用）搬进远端沙箱执行。
//
// # 为什么这层在这里
//
// pkgprocx 补了 Executor 可换缝（oekit/pkg#623）后，acpx 的 CLI agent 调用
// 可以整体换执行面：argv/env/工作目录原样送进沙箱（同路径挂载 ⇒ 目录语义
// 零改写），事件流判据（OnLine 逐行）不变。issue #37 C2「本仓没有容器
// 运行时」的 agent 面由此补上：隔离档从子进程提到容器/虚机。
//
// # 结果面与本地执行同源（Executor 契约四条，缺一即语义分叉）
//
//   - 沙箱墙钟收场 ⇒ ErrTimeout；调用方 ctx 取消/到期 ⇒ ErrCanceled
//     （本地同款语义：调用方自己的 deadline 也算取消）；
//   - 非零退出 ⇒ error（含 stderr 尾巴）+ ExitCode 携带；
//   - 截断走 StdoutTruncated/StderrTruncated 布尔（MaxStdout 上限与本地
//     同缺省 8MB）；
//   - OnLine 逐行补发一次（不带换行、空行不回调、首个 panic 后熔断——
//     lineWriter 同款语义）；补发时点在执行结束后，流式**体验**可滞后，
//     逐行**判据**不缺。远程面不丢长行（本地 1MB 上限是内存护栏，这里
//     全文已在手）——对账判据只会更严不会更松。
package osbsandbox

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/oagentkit/guardx/backend"
	"github.com/oagentkit/guardx/sandbox"
	pkgprocx "github.com/oekit/pkg/procx"
)

// defaultReplayCapStdout 采集上限缺省（与 pkgprocx 的 maxChildStdout 同值 8MB）。
const defaultReplayCapStdout = 8 << 20

// Executor pkgprocx.Executor 的沙箱实现。
type Executor struct {
	backend      *OpenSandbox
	defaultImage string
	images       map[string]string // argv[0] 基名 → 镜像（agent CLI 通常同名）
}

// NewExecutor 按配置构造沙箱执行器（缺省镜像 + 可选按名覆盖）。
func (c Settings) NewExecutor() *Executor {
	imgs := make(map[string]string, len(c.AgentImages))
	for k, v := range c.AgentImages {
		imgs[k] = v
	}
	return &Executor{
		backend:      c.NewBackend(),
		defaultImage: c.AgentImage,
		images:       imgs,
	}
}

// CurrentExecutor 当前配置的 agent 执行器：声明了验证/agent 镜像面才给
// （未装配 = false，调用方走本地）。构造便宜（按调用现拼）。
func CurrentExecutor() (*Executor, bool) {
	s, ok := Current()
	if !ok || s.AgentImage == "" {
		return nil, false
	}
	return s.NewExecutor(), true
}

// Egress 委托底层沙箱后端的声明面门禁（禁网装配 + 探测齐备才报 denied）。
// 消费方（acpxsandbox 的档位自报）按「实际跑在哪」声明时用它。
func (e *Executor) Egress() sandbox.EgressMode { return e.backend.Egress() }

// Exec 实现 pkgprocx.Executor（契约见包头）。
func (e *Executor) Exec(ctx context.Context, req pkgprocx.RunRequest) (pkgprocx.RunResult, error) {
	if len(req.Argv) == 0 {
		return pkgprocx.RunResult{ExitCode: -1}, fmt.Errorf("osbsandbox: 空 argv——无从执行")
	}
	name := req.Argv[0]
	job := backend.Job{
		Image:   e.imageFor(name),
		Args:    req.Argv,
		Env:     req.Env, // 已是实值 K=V（procx.ChildEnv 归一）
		WorkDir: req.Dir,
		Budget:  sandbox.Budget{WallClock: req.Timeout},
	}
	if req.Dir != "" {
		job.Mounts = []backend.Mount{{Source: req.Dir, Target: req.Dir}} // 同路径挂载
	}
	res, err := e.backend.Exec(ctx, job)
	got := e.runResult(res, req)
	if err != nil {
		// 错误/取消/超时路径同样裁剪并带回已采集输出与截断事实（#321：对齐
		// pkgprocx RunResult「错误返回路径也结构化透出」的契约，排障现场不丢）。
		if ctx.Err() != nil {
			return got, fmt.Errorf("procx: %s %w: %w", name, pkgprocx.ErrCanceled, ctx.Err())
		}
		return got, fmt.Errorf("procx: %s 执行失败: %w", name, err)
	}
	switch {
	case isBudgetExceeded(res.Detail):
		got.ExitCode = -1
		return got, fmt.Errorf("procx: %s %w（%s）", name, pkgprocx.ErrTimeout, req.Timeout)
	case !res.OK:
		got.ExitCode = res.ExitCode
		return got, fmt.Errorf("procx: %s 执行失败: exit status %d: %s",
			name, res.ExitCode, tailSnippet(got.Stderr, 400))
	default:
		got.ExitCode = res.ExitCode
		return got, nil
	}
}

// runResult 后端结果 → pkgprocx.RunResult：采集上限裁剪、流层截断事实合并
// （Detail 里的 stdout_truncated/stderr_truncated/stream_truncated——流层已
// 截断时即便正文短于 MaxStdout 也如实置位，不把截断伪装成完整）与 OnLine 逐行补发。
func (e *Executor) runResult(res backend.Result, req pkgprocx.RunRequest) pkgprocx.RunResult {
	out, outTrunc := capStream(res.Stdout, req.MaxStdout)
	errOut, errTrunc := capStream(res.Stderr, req.MaxStdout)
	streamTrunc := detailBool(res.Detail, "stream_truncated")
	if detailBool(res.Detail, "stdout_truncated") || streamTrunc {
		outTrunc = true
	}
	if detailBool(res.Detail, "stderr_truncated") || streamTrunc {
		errTrunc = true
	}
	got := pkgprocx.RunResult{
		Stdout: out, Stderr: errOut,
		StdoutTruncated: outTrunc, StderrTruncated: errTrunc,
		ExitCode: -1,
	}
	replayLines(out, req.OnLine)
	return got
}

// detailBool 读取 backend.Result.Detail 的布尔标记（缺失/类型不符 = false）。
func detailBool(detail any, key string) bool {
	m, ok := detail.(map[string]any)
	if !ok {
		return false
	}
	v, ok := m[key].(bool)
	return ok && v
}

// imageFor 按 argv[0] 基名取镜像（agent CLI 与镜像同名是缺省约定），无映射
// 落缺省镜像。
func (e *Executor) imageFor(argv0 string) string {
	if img, ok := e.images[filepath.Base(argv0)]; ok {
		return img
	}
	return e.defaultImage
}

// isBudgetExceeded 沙箱墙钟收场判定（backend.Result.Detail 的 budget 标记）。
func isBudgetExceeded(detail any) bool {
	m, ok := detail.(map[string]any)
	return ok && m["budget_exceeded"] == "wall_clock"
}

// capStream 采集上限裁剪（MaxStdout 0 = 8MB 缺省），返回裁剪事实。
func capStream(s string, limit int) (string, bool) {
	if limit <= 0 {
		limit = defaultReplayCapStdout
	}
	if len(s) <= limit {
		return s, false
	}
	cut := limit
	for cut < len(s) && !utf8.RuneStart(s[cut]) { // 不腰斩多字节（tailSnippet 同款）
		cut++
	}
	return s[:cut], true
}

// tailSnippet stderr 尾巴（≤400 字节，rune 对齐）——与 pkgprocx 同款判词面。
func tailSnippet(s string, limit int) string {
	s = strings.TrimSpace(s)
	if len(s) <= limit {
		return s
	}
	cut := len(s) - limit
	for cut < len(s) && !utf8.RuneStart(s[cut]) {
		cut++
	}
	return s[cut:]
}

// replayLines OnLine 逐行补发（lineWriter 同款语义）：不带换行、空行不回调、
// 首个 panic 后熔断不再回调（stdout 全文仍在——回调缺陷只丢行回调）。
func replayLines(out string, onLine func(string)) {
	if onLine == nil {
		return
	}
	broken := false
	for out != "" {
		line := out
		if i := strings.IndexByte(out, '\n'); i >= 0 {
			line, out = out[:i], out[i+1:]
		} else {
			out = ""
		}
		if line == "" {
			continue
		}
		if broken {
			return
		}
		func() {
			defer func() {
				if recover() != nil {
					broken = true
				}
			}()
			onLine(line)
		}()
	}
}
