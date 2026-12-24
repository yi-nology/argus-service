package osbsandbox

// #321 回归：SSE 流解析有界捕获（总量/单行/多行 data 帧）+ 中断/取消/墙钟
// 路径保留已采集的半截输出并向调用方透出截断事实。

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/oagentkit/guardx/backend"
	"github.com/oagentkit/guardx/sandbox"
	pkgprocx "github.com/oekit/pkg/procx"
)

// TestParseCommandStreamCaptureBounded 大量输出/超长行不得无上限占用内存；
// 截断留痕且仍能认出终态（判据不因截断失真）。
func TestParseCommandStreamCaptureBounded(t *testing.T) {
	t.Run("总量上限：超 8MB 停止增长并标记截断，终态仍识别", func(t *testing.T) {
		const chunk = 512 << 10 // 单事件 512KB（行 < 1MB 单行上限）
		var b strings.Builder
		b.WriteString(`{"type":"init","text":"cmd-1"}` + "\n\n")
		pad := strings.Repeat("a", chunk)
		for i := 0; i < 20; i++ { // 10MB 输出 > 8MB 捕获上限
			b.WriteString(`{"type":"stdout","text":"` + pad + `"}` + "\n\n")
		}
		b.WriteString(`{"type":"execution_complete","exit_code":0}` + "\n\n")
		res, err := osbParseCommandStream(strings.NewReader(b.String()))
		if err != nil {
			t.Fatalf("解析失败: %v", err)
		}
		if !res.terminalSeen || !res.ok {
			t.Fatalf("超限后仍应认出终态: %+v", res)
		}
		if len(res.stdout) != maxStreamCaptureBytes {
			t.Fatalf("stdout 捕获长度 = %d, want %d", len(res.stdout), maxStreamCaptureBytes)
		}
		if !res.stdoutTruncated {
			t.Fatal("stdout 截断未留痕")
		}
	})
	t.Run("单行上限：超长行丢弃并排空，后续事件与终态仍识别", func(t *testing.T) {
		input := `{"type":"stdout","text":"` + strings.Repeat("B", maxStreamLineBytes+4096) + `"}` + "\n\n" +
			`{"type":"stdout","text":"tail"}` + "\n\n" +
			`{"type":"execution_complete","exit_code":0}` + "\n\n"
		res, err := osbParseCommandStream(strings.NewReader(input))
		if err != nil {
			t.Fatalf("解析失败: %v", err)
		}
		if !res.ok || res.stdout != "tail" {
			t.Fatalf("超长行后应继续解析: %+v", res)
		}
		if !res.streamTruncated {
			t.Fatal("超长行丢弃未留痕")
		}
	})
	t.Run("多行 data 帧累积：无空行洪泛不无限膨胀", func(t *testing.T) {
		var b strings.Builder
		part := strings.Repeat("C", 256<<10)
		for i := 0; i < 16; i++ { // 16 × 256KB = 4MB data 累积无空行，超 1MB 帧上限
			b.WriteString("data: " + part + "\n")
		}
		b.WriteString("\n")
		b.WriteString(`data: {"type":"execution_complete","exit_code":0}` + "\n\n")
		res, err := osbParseCommandStream(strings.NewReader(b.String()))
		if err != nil {
			t.Fatalf("解析失败: %v", err)
		}
		if !res.ok || !res.streamTruncated {
			t.Fatalf("data 帧溢出应丢弃整帧并留痕，终态仍识别: %+v", res)
		}
		if res.stdout != "" {
			t.Fatalf("溢出 data 帧不应进输出: %q", res.stdout)
		}
	})
}

// TestParseCommandStreamKeepsPartialOutputOnInterrupt 流断无终态时错误仍返回，
// 但已采集的 stdout/stderr 必须随结果返回（#321：旧实现在无终态分支直接丢弃）。
func TestParseCommandStreamKeepsPartialOutputOnInterrupt(t *testing.T) {
	input := `{"type":"init","text":"cmd-1"}` + "\n\n" +
		`{"type":"stdout","text":"partial-out"}` + "\n\n" +
		`{"type":"stderr","text":"partial-err"}` + "\n\n"
	res, err := osbParseCommandStream(strings.NewReader(input))
	if err == nil {
		t.Fatal("无终态应报错")
	}
	if res.stdout != "partial-out" || res.stderr != "partial-err" {
		t.Fatalf("中断路径丢弃已采集输出: %+v", res)
	}
}

// TestOpenSandboxWallClockKeepsPartialOutput 客户端墙钟收场须带回已采集的
// stdout/stderr 与预算标记（#321：此前墙钟分支丢弃已收输出）。
func TestOpenSandboxWallClockKeepsPartialOutput(t *testing.T) {
	f := &fakeOSB{
		hangCommand: true,
		hangPrefix: `{"type":"stdout","text":"partial-before-timeout"}` + "\n\n" +
			`{"type":"stderr","text":"warn-before-timeout"}` + "\n\n",
	}
	o, _ := newFakeOSB(t, f)
	res, err := o.Exec(context.Background(), backend.Job{
		Image: "img", Args: []string{"run"}, Budget: sandbox.Budget{WallClock: 120 * time.Millisecond},
	})
	if err != nil {
		t.Fatalf("墙钟收场是作业失败不是基础设施故障: %v", err)
	}
	if res.OK {
		t.Fatal("墙钟收场必须 OK=false")
	}
	if res.Stdout != "partial-before-timeout" {
		t.Fatalf("墙钟收场丢弃已采集 stdout: %q", res.Stdout)
	}
	if !strings.Contains(res.Stderr, "warn-before-timeout") || !strings.Contains(res.Stderr, errWallClock.Error()) {
		t.Fatalf("墙钟 stderr 应保留部分输出并附预算标记: %q", res.Stderr)
	}
	if res.Detail.(map[string]any)["budget_exceeded"] != "wall_clock" {
		t.Fatalf("Detail 应记预算收场: %+v", res.Detail)
	}
}

// TestExecutorCancelKeepsPartialOutput 调用方取消经 Executor 返回 ErrCanceled
// 语义，且已采集的部分输出随 RunResult 返回（#321：与本地 procx interrupted
// 契约对齐）。
func TestExecutorCancelKeepsPartialOutput(t *testing.T) {
	dir := t.TempDir()
	f := &fakeOSB{
		hangCommand: true,
		hangPrefix:  `{"type":"stdout","text":"partial-on-cancel"}` + "\n\n",
	}
	ex := newFakeExecutor(t, f, Settings{
		AgentImage: "a:1",
		Mounts:     MountPolicy{AllowedSources: []string{dir}, AllowWritable: true},
	})
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	var lines []string
	got, err := ex.Exec(ctx, pkgprocx.RunRequest{
		Argv:   []string{"x"},
		Dir:    dir,
		OnLine: func(l string) { lines = append(lines, l) },
	})
	if err == nil {
		t.Fatal("调用方取消应报错")
	}
	if !errors.Is(err, pkgprocx.ErrCanceled) {
		t.Fatalf("应为 ErrCanceled 语义: %v", err)
	}
	if got.Stdout != "partial-on-cancel" {
		t.Fatalf("取消路径丢弃已采集 stdout: %q (err=%v)", got.Stdout, err)
	}
	if len(lines) != 1 || lines[0] != "partial-on-cancel" {
		t.Fatalf("取消路径 OnLine 补发应保留已收行: %v", lines)
	}
}
