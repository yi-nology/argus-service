// opensandboxexec.go —— 执行面（execd）管道：命令请求体、SSE 收流与就绪探测。
//
// 拆分只为满足单文件 400 行阈值。自报与步骤契约在 opensandbox.go；
// lifecycle 请求骨架在 opensandboxwire.go；禁网面在 opensandboxegress.go。
package osbsandbox

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/oekit/pkg/errors"
)

// errWallClock 墙钟预算到点的内部标记（经 context.Cause 传递）。
var errWallClock = errors.New("osbsandbox: 作业超出墙钟预算")

// 流式收流护栏（#321）：单路 stdout/stderr 捕获上限 8MB（与 pkgprocx
// maxChildStdout 缺省同值）、单行长度上限 1MB（与 pkgprocx lineWriter
// maxLineLen 同值——claude stream-json 每事件一行，单行无换行洪泛会绕过
// 采集限容）。超限只丢内容不丢流：继续排空事件到终态，判据不因截断失真。
const (
	maxStreamCaptureBytes = 8 << 20
	maxStreamLineBytes    = 1 << 20
)

// osbCommandBody execd 命令请求体。argv 与 command 二选一——本实现只用 argv
// （与 backend.Job.Args 的 exec 形态对齐，不经 shell）。
type osbCommandBody struct {
	Argv    []string          `json:"argv,omitempty"`
	Cwd     string            `json:"cwd,omitempty"`
	Timeout int64             `json:"timeout,omitempty"` // 毫秒（线上契约单位）
	Env     map[string]string `json:"envs,omitempty"`
}

// osbSSEEvent 执行流事件的 JSON 形态（NDJSON 行与 data: 帧共用同一载荷）。
type osbSSEEvent struct {
	Type     string       `json:"type"`
	Text     string       `json:"text"`
	ExitCode *int         `json:"exit_code"`
	Error    *osbSSEError `json:"error"`
}

// osbSSEError error 事件的明细（非零退出走 error.exit_code，不是 exit_code）。
type osbSSEError struct {
	Name     string `json:"ename"`
	Value    string `json:"evalue"`
	ExitCode *int   `json:"exit_code"`
}

// osbRunResult 一次命令执行的收流结果。terminalSeen=false 表示流里没有终态
// 事件——命令是否跑完不可判，属基础设施故障而不是作业失败。
type osbRunResult struct {
	cmdID          string
	stdout         string
	stderr         string
	exitCode       int
	ok             bool
	commandTimeout bool
	terminalSeen   bool
	// 流层捕获截断事实（#321）：超上限/超长行/待派发 data 溢出被丢弃。
	// 经 Result.Detail 透给 Executor，与 pkgprocx RunResult 截断布尔对齐
	// （任何返回路径都留痕）。
	stdoutTruncated bool
	stderrTruncated bool
	streamTruncated bool
}

// pingExecd 执行面就绪探测（GET /ping）。
func (o *OpenSandbox) pingExecd(ctx context.Context, execdURL string, headers map[string]string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, execdURL+"/ping", nil)
	if err != nil {
		return errors.Wrap(ErrOpenSandboxCall, "osbsandbox: 构造就绪探测失败: "+err.Error())
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := o.client.Do(req)
	if err != nil {
		return errors.Wrap(ErrOpenSandboxCall, "osbsandbox: 执行面不可达: "+err.Error())
	}
	defer func() { _ = resp.Body.Close() }()
	return osbExecdExpectOK(resp)
}

// osbExecdExpectOK execd 非 2xx 即错（execd 与 lifecycle 各有鉴权面，报错分名）。
func osbExecdExpectOK(resp *http.Response) error {
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}
	msg, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<12))
	return errors.Wrap(ErrOpenSandboxCall, fmt.Sprintf("osbsandbox: execd 返回 %s: %s",
		resp.Status, strings.TrimSpace(string(msg))))
}

// runCommand 在沙箱内执行一条命令（POST execd /command），收 SSE 流到终态。
func (o *OpenSandbox) runCommand(ctx context.Context, execdURL string, headers map[string]string, body osbCommandBody) (osbRunResult, error) {
	buf, err := json.Marshal(body)
	if err != nil {
		return osbRunResult{}, errors.Wrap(ErrOpenSandboxCall, "osbsandbox: 编码命令请求失败: "+err.Error())
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, execdURL+"/command", bytes.NewReader(buf))
	if err != nil {
		return osbRunResult{}, errors.Wrap(ErrOpenSandboxCall, "osbsandbox: 构造命令请求失败: "+err.Error())
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := o.client.Do(req)
	if err != nil {
		return osbRunResult{}, errors.Wrap(ErrOpenSandboxCall, "osbsandbox: execd 不可达: "+err.Error())
	}
	defer func() { _ = resp.Body.Close() }()
	if err := osbExecdExpectOK(resp); err != nil {
		return osbRunResult{}, err
	}
	return osbParseCommandStream(resp.Body)
}

// osbParseCommandStream 解析执行流：逐事件拼 stdout/stderr，认准终态。
//
// 帧形态两条都认（与官方 SDK streaming.go 同口径）：
//
//   - NDJSON（execd 的实际形态）：一行一个裸 JSON 对象——Content-Type 虽是
//     text/event-stream，字节面不是 data: 帧；
//   - spec 的 SSE 形态：data: 前缀行 + 空行分隔（多行 data 以 \n 连接）。
//
// 终态只有两种（spec 明言）：execution_complete（成功，exit 0）与 error
// （失败，非零退出走 error.exit_code）。流结束而不带终态 = 连接中断/服务端
// 异常——「读到流尾」不等于「跑完了」，响亮报错，不装作成功也不装作失败。
func osbParseCommandStream(r io.Reader) (osbRunResult, error) {
	var (
		res       osbRunResult
		out       strings.Builder
		errOut    strings.Builder
		data      []string
		dataBytes int
		dataOver  bool
		terminal  bool
		first     = true
	)
	handle := func(payload string) {
		var ev osbSSEEvent
		if json.Unmarshal([]byte(payload), &ev) != nil {
			return // 非 JSON 载荷：不认（与 SDK 同口径的容错面，不当事件）
		}
		switch ev.Type {
		case "init":
			res.cmdID = ev.Text
		case "stdout":
			if cappedWrite(&out, ev.Text, maxStreamCaptureBytes) {
				res.stdoutTruncated = true
			}
		case "stderr":
			if cappedWrite(&errOut, ev.Text, maxStreamCaptureBytes) {
				res.stderrTruncated = true
			}
		case "execution_complete":
			res.ok = true
			if ev.ExitCode != nil {
				res.exitCode = *ev.ExitCode
			}
			terminal = true
		case "error":
			res.exitCode = -1 // 不谎报 0：error 不带 exit_code 时退出码不可知
			if ev.Error != nil {
				if ev.Error.ExitCode != nil {
					res.exitCode = *ev.Error.ExitCode
				}
				if ev.Error.Name == "CommandTimeout" {
					res.commandTimeout = true
				}
				if ev.Error.Name != "" || ev.Error.Value != "" {
					msg := ev.Error.Name + ": " + ev.Error.Value
					if errOut.Len() > 0 {
						msg = "\n" + msg
					}
					if cappedWrite(&errOut, msg, maxStreamCaptureBytes) {
						res.stderrTruncated = true
					}
				}
			}
			terminal = true
		}
	}
	// 行读取走 ReadSlice 分片 + 有界累积（readLineLimited）：单行超长只丢弃不
	// 放大内存，其余事件行照常切分；缓冲区取小值避免按行长预分配。
	br := bufio.NewReaderSize(r, 64<<10)
	for {
		raw, tooLong, rerr := readLineLimited(br, maxStreamLineBytes)
		line := strings.TrimRight(string(raw), "\r\n")
		if first {
			line = strings.TrimPrefix(line, "\ufeff") // SSE 允许流首一个 BOM
			first = false
		}
		switch {
		case tooLong:
			// 超长行整行丢弃（readLineLimited 已排空到行尾）：不进 data 累积，
			// 也不触发 handle——截断事实留痕（streamTruncated）。
			res.streamTruncated = true
		case line == "":
			if len(data) > 0 && !dataOver {
				handle(strings.Join(data, "\n"))
			}
			data = data[:0]
			dataBytes = 0
			dataOver = false
		case strings.HasPrefix(line, "{"):
			handle(line) // NDJSON：逐行即事件，立即派发（不等空行）
		case strings.HasPrefix(line, "data:"):
			part := strings.TrimPrefix(strings.TrimPrefix(line, "data:"), " ")
			if !dataOver && dataBytes+len(part) > maxStreamLineBytes {
				// 多行 data 帧累积上限：当前待派发事件超限即整帧丢弃到下一个空行，
				// 防「只发 data: 不发空行」把内存无限撑大。
				dataOver = true
				data = data[:0]
				dataBytes = 0
				res.streamTruncated = true
			}
			if !dataOver {
				data = append(data, part)
				dataBytes += len(part)
			}
		}
		if terminal || rerr != nil {
			break
		}
	}
	if !terminal && len(data) > 0 && !dataOver {
		handle(strings.Join(data, "\n")) // 流尾收口：尾事件不带空行也要认（SDK 同口径）
	}
	// 输出在任何返回路径都写回（#321）：无终态/中断/取消时已采集的半截输出
	// 不丢弃，由 Exec 的墙钟收场与 Executor 错误路径原样带回排障。
	res.stdout = out.String()
	res.stderr = errOut.String()
	if !terminal {
		return res, errors.Wrap(ErrOpenSandboxCall,
			"osbsandbox: execd 流未见终态事件（连接中断或服务端异常）——命令是否跑完不可判")
	}
	res.terminalSeen = true
	return res, nil
}

// cappedWrite 向 builder 追加输出但不超过 capBytes：超限只保留能放下的前缀
// （rune 对齐，不腰斩多字节）并返回截断事实；上限已满后不再增长（调用方继续
// 排空事件流到终态，判据不因截断失真）。
func cappedWrite(b *strings.Builder, s string, capBytes int) bool {
	if s == "" {
		return false
	}
	remain := capBytes - b.Len()
	if remain <= 0 {
		return true
	}
	if len(s) <= remain {
		b.WriteString(s)
		return false
	}
	cut := remain
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	b.WriteString(s[:cut])
	return true
}

// readLineLimited 读取一行（含换行）但最多保留 max 字节：超过部分在本行内
// 继续读到行尾后丢弃（tooLong=true），保证单行无换行洪泛不放大内存，后续
// 事件行仍能正确切分。读到 EOF 返回已收内容与 io.EOF（与 ReadString 同）。
func readLineLimited(br *bufio.Reader, max int) (line []byte, tooLong bool, err error) {
	for {
		frag, rerr := br.ReadSlice('\n')
		if !tooLong {
			room := max - len(line)
			if len(frag) > room {
				tooLong = true
				if room > 0 {
					line = append(line, frag[:room]...)
				}
			} else {
				line = append(line, frag...)
			}
		}
		if rerr == bufio.ErrBufferFull {
			continue
		}
		if rerr != nil {
			return line, tooLong, rerr
		}
		return line, tooLong, nil
	}
}

// osbMarkTruncation 把流式捕获截断事实登记进 Result.Detail（与 budget_exceeded
// 同面），供 Executor 对齐 pkgprocx RunResult 的截断布尔（任何返回路径都留痕）。
func osbMarkTruncation(detail map[string]any, run osbRunResult) {
	if run.stdoutTruncated {
		detail["stdout_truncated"] = true
	}
	if run.stderrTruncated {
		detail["stderr_truncated"] = true
	}
	if run.streamTruncated {
		detail["stream_truncated"] = true
	}
}

// appendWallClockStderr 墙钟收场 stderr：保留已采集的半截 stderr，再追加上
// 墙钟预算标记（与 execd 服务端 CommandTimeout 的拼接口径一致）。
func appendWallClockStderr(partial string) string {
	if partial == "" {
		return errWallClock.Error()
	}
	return partial + "\n" + errWallClock.Error()
}
