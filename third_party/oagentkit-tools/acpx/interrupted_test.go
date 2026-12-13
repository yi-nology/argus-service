package acpx

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	pkgprocx "github.com/oekit/pkg/procx"
)

// ---------- 中断路径回归（tools#46 契约的另一半：中断不吞 + 文本不丢） ----------

// fakeExec 假执行面（注入 pkgprocx.Executor）：按 procx 的行拆分语义逐行补发
// stdout（末尾残行也补发——与 procx 行缓冲 flush 同款），随后返回给定错误。
//
// 为什么不靠真实子进程 + 真实超时：本组用例要断言的是**结果装配语义**
// （已收到的文本是否被保留），不是进程时序。注入执行面把时序从断言里彻底
// 去掉 ⇒ 用例确定性 ⇒ -count=20 稳定。真实子进程路径另有一组端到端用例
// （TestInterruptedRealProcessKeepsText）兜住「管道读取侧」这一层。
type fakeExec struct {
	stdout string
	stderr string
	err    error
}

func (f fakeExec) Exec(ctx context.Context, req pkgprocx.RunRequest) (pkgprocx.RunResult, error) {
	if req.OnLine != nil {
		rest := f.stdout
		for {
			i := strings.IndexByte(rest, '\n')
			if i < 0 {
				if rest != "" {
					req.OnLine(rest) // 末尾残行（procx 行缓冲 flush 同款）
				}
				break
			}
			if line := rest[:i]; line != "" {
				req.OnLine(line)
			}
			rest = rest[i+1:]
		}
	}
	return pkgprocx.RunResult{Stdout: f.stdout, Stderr: f.stderr, ExitCode: -1}, f.err
}

// timeoutErr 假超时错（errors.Is 口径与 procx 一致：包着 ErrTimeout）。
func timeoutErr() error { return fmt.Errorf("procx: fake %w（2s）", pkgprocx.ErrTimeout) }

// canceledErr 假取消错（errors.Is 口径与 procx 一致：包着 ErrCanceled）。
func canceledErr() error {
	return fmt.Errorf("procx: fake %w: %w", pkgprocx.ErrCanceled, context.Canceled)
}

// signaledExitError 造一个「被信号杀死」的执行错：真跑一次自杀进程取真实
// WaitStatus——信号态无法手工构造，假装出来的状态位没有判据价值。
func signaledExitError(t *testing.T) error {
	t.Helper()
	err := exec.Command("/bin/sh", "-c", "kill -TERM $$").Run()
	if err == nil {
		t.Fatal("自杀进程应当失败")
	}
	return err
}

// TestKimiInterruptedKeepsAllText 中断路径的核心回归（tools#46）：
// 超时被中断时，子进程**已经写出**的正文必须全部保留在 RunResult 上——
// 不只最后一条 assistant 消息（中间消息曾被整段丢弃），末尾写到一半的行
// 也要抢救（该行 JSON 不完整、解析不出正文，此前只落在 Raw 里）。
// 同时：err 照常上抛（中断不吞）、Interrupted=true（半截文本不代理终态）。
func TestKimiInterruptedKeepsAllText(t *testing.T) {
	stdout := `{"role":"assistant","content":"第一段"}` + "\n" +
		`{"role":"assistant","content":"第二段"}` + "\n" +
		`{"role":"assistant","content":"第三段（写到一半被杀）`
	k := NewKimi()
	res, err := k.Run(context.Background(), RunRequest{
		Prompt:   "x",
		Executor: fakeExec{stdout: stdout, err: timeoutErr()},
	})
	if !errors.Is(err, pkgprocx.ErrTimeout) {
		t.Fatalf("超时须如实上抛（中断不吞）: %v", err)
	}
	if res == nil {
		t.Fatal("中断路径必须带 RunResult——部分文本不得被丢弃")
	}
	if !res.Interrupted {
		t.Fatal("Interrupted 标记缺失")
	}
	for _, want := range []string{"第一段", "第二段", "第三段（写到一半被杀）"} {
		if !strings.Contains(res.Text, want) {
			t.Fatalf("已产出的文本被丢弃 %q：Text=%q", want, res.Text)
		}
	}
	if string(res.Raw) != stdout {
		t.Fatalf("Raw 必须保留全部 stdout：%q", res.Raw)
	}
}

// TestKimiInterruptedVariants 中断的三种形态（超时/取消/被信号杀死）语义一致：
// err 如实上抛、Interrupted=true、已收到的正文保留。
func TestKimiInterruptedVariants(t *testing.T) {
	stdout := `{"role":"assistant","content":"被杀前的部分正文"}` + "\n"
	cases := []struct {
		name string
		err  error
	}{
		{"timeout", timeoutErr()},
		{"canceled", canceledErr()},
		{"signaled", signaledExitError(t)},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			k := NewKimi()
			res, err := k.Run(context.Background(), RunRequest{
				Prompt:   "x",
				Executor: fakeExec{stdout: stdout, err: c.err},
			})
			if err == nil {
				t.Fatal("中断类执行错不得被吞")
			}
			if res == nil || !res.Interrupted {
				t.Fatalf("中断形态应为 RunResult{Interrupted:true}: %+v", res)
			}
			if res.Text != "被杀前的部分正文" {
				t.Fatalf("部分文本丢失: %q", res.Text)
			}
		})
	}
}

// TestKimiInterruptedNoOutput 中断且一个字都没产出：不得凭空造正文，
// 但仍须带 RunResult（Interrupted=true）并如实上抛 err。
func TestKimiInterruptedNoOutput(t *testing.T) {
	k := NewKimi()
	res, err := k.Run(context.Background(), RunRequest{
		Prompt:   "x",
		Executor: fakeExec{err: timeoutErr()},
	})
	if !errors.Is(err, pkgprocx.ErrTimeout) {
		t.Fatalf("超时应如实上抛: %v", err)
	}
	if res == nil || !res.Interrupted {
		t.Fatalf("中断形态应为 RunResult{Interrupted:true}: %+v", res)
	}
	if res.Text != "" || len(res.Raw) != 0 {
		t.Fatalf("无产出不得凭空造正文: %+v", res)
	}
}

// TestInterruptedProvidersKeepPartialText 同族 provider 的中断路径：
// 此前 claude/pi/mimo/codex/gemini/opencode/generic/mcode 在中断时一律
// return nil, err——部分正文连同 Raw 一起蒸发，宿主无从知道「跑到哪一步了」。
// 现在统一：RunResult 带部分正文 + Interrupted=true，err 照常上抛。
func TestInterruptedProvidersKeepPartialText(t *testing.T) {
	cases := []struct {
		name     string
		agent    Agent
		stdout   string
		wantText string
	}{
		{
			name:     "claude",
			agent:    NewClaudeCode(),
			stdout:   `{"type":"assistant","message":{"content":[{"type":"text","text":"claude 部分正文"}]}}` + "\n",
			wantText: "claude 部分正文",
		},
		{
			name:     "mimo",
			agent:    NewMimo(),
			stdout:   `{"type":"text","part":{"text":"mimo 部分正文"}}` + "\n",
			wantText: "mimo 部分正文",
		},
		{
			name:     "codex",
			agent:    NewCodex(),
			stdout:   `{"type":"item.completed","item":{"item_type":"assistant_message","text":"codex 部分正文"}}` + "\n",
			wantText: "codex 部分正文",
		},
		{
			// pi 的正文只在 message_end（终态）里解析，delta 事件本适配器不解析：
			// 终态前无正文可留，但 Raw 必须带全部字节（排障面不丢）。
			name:     "pi",
			agent:    NewPi(),
			stdout:   `{"type":"session","id":"sess-1"}` + "\n",
			wantText: "",
		},
		{
			// gemini/opencode/mcode 是单对象信封协议：写到一半的信封抢救已写出的片段。
			name:     "gemini",
			agent:    NewGemini(),
			stdout:   `{"response":"gemini 部分正`,
			wantText: "gemini 部分正",
		},
		{
			name:     "opencode",
			agent:    NewOpenCode(),
			stdout:   `{"text":"opencode 部分正`,
			wantText: "opencode 部分正",
		},
		{
			name:     "mcode",
			agent:    NewMcode(),
			stdout:   `{"output":"mcode 部分正`,
			wantText: "mcode 部分正",
		},
		{
			// 通用 agent 的非 JSON 协议：stdout 即正文。
			name:     "generic-plain",
			agent:    NewGenericAgent("plain", []string{"fake", "{prompt}"}, false),
			stdout:   "plain 部分正文",
			wantText: "plain 部分正文",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			res, err := c.agent.Run(context.Background(), RunRequest{
				Prompt:   "x",
				Executor: fakeExec{stdout: c.stdout, err: timeoutErr()},
			})
			if !errors.Is(err, pkgprocx.ErrTimeout) {
				t.Fatalf("超时须如实上抛（中断不吞）: %v", err)
			}
			if res == nil {
				t.Fatal("中断路径必须带 RunResult——部分文本不得被丢弃")
			}
			if !res.Interrupted {
				t.Fatal("Interrupted 标记缺失")
			}
			if res.Text != c.wantText {
				t.Fatalf("部分文本不对：Text=%q want %q", res.Text, c.wantText)
			}
			if string(res.Raw) != c.stdout {
				t.Fatalf("Raw 必须保留全部 stdout：%q", res.Raw)
			}
		})
	}
}

// TestNonInterruptedPathUnchanged 非中断路径行为不变：
//  1. 非中断的执行错（跑完了但退出码非零）⇒ 照旧原样上抛，不产出 RunResult；
//  2. kimi 的「终态优先」路径（收到过 assistant 消息）⇒ 照旧以结果为准、err 为 nil。
func TestNonInterruptedPathUnchanged(t *testing.T) {
	failErr := fmt.Errorf("procx: fake 执行失败: exit status 2")
	opencode := NewOpenCode()
	res, err := opencode.Run(context.Background(), RunRequest{
		Prompt:   "x",
		Executor: fakeExec{stdout: `{"text":"x"}`, err: failErr},
	})
	if !errors.Is(err, failErr) {
		t.Fatalf("非中断执行错须原样上抛: %v", err)
	}
	if res != nil {
		t.Fatalf("非中断路径行为不变（不产出 RunResult）: %+v", res)
	}

	k := NewKimi()
	res, err = k.Run(context.Background(), RunRequest{
		Prompt:   "x",
		Executor: fakeExec{stdout: `{"role":"assistant","content":"跑完了"}` + "\n", err: failErr},
	})
	if err != nil {
		t.Fatalf("终态优先路径照旧以结果为准（err 为 nil）: %v", err)
	}
	if res == nil || res.Text != "跑完了" || res.Interrupted {
		t.Fatalf("终态优先路径行为不变: %+v", res)
	}
}

// TestInterruptedRealProcessKeepsText 真实子进程路径（管道读取侧）端到端：
// 假 CLI 先写正文、再 touch 标记文件（证明「确实写出了」）、随后阻塞；
// 测试等标记出现后才取消 ctx ⇒ 中断点必定在产出之后，不靠 sleep 赌时序。
func TestInterruptedRealProcessKeepsText(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "marker")
	t.Setenv("ACPX_TEST_MARKER", marker)
	bin := fakeCLI(t, `printf '{"role":"assistant","content":"真实进程的部分正文"}'
touch "$ACPX_TEST_MARKER"
sleep 30
`)
	k := NewKimi()
	k.Bin = bin

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	type outcome struct {
		res *RunResult
		err error
	}
	done := make(chan outcome, 1)
	go func() {
		res, err := k.Run(ctx, RunRequest{Prompt: "x", Env: []string{"ACPX_TEST_MARKER"}})
		done <- outcome{res, err}
	}()
	waitForMarker(t, marker, 15*time.Second)
	cancel()
	got := <-done

	if !errors.Is(got.err, pkgprocx.ErrCanceled) {
		t.Fatalf("取消须如实上抛: %v", got.err)
	}
	if got.res == nil {
		t.Fatal("中断路径必须带 RunResult——部分文本不得被丢弃")
	}
	if !got.res.Interrupted {
		t.Fatal("Interrupted 标记缺失")
	}
	if got.res.Text != "真实进程的部分正文" {
		t.Fatalf("已产出的文本被丢弃: %q", got.res.Text)
	}
	if !strings.Contains(string(got.res.Raw), "真实进程的部分正文") {
		t.Fatalf("Raw 丢失已产出的字节: %q", got.res.Raw)
	}
}

// TestInterruptedRealProcessTimeoutKeepsText 超时形态的真实子进程端到端：
// 预算 2s（spawn 抖动的充分余量——此前 300ms 预算在负载下会「杀在产出之前」，
// 那是预算过紧而非文本丢失），子进程先写正文再阻塞 ⇒ 超时后正文必须保留。
func TestInterruptedRealProcessTimeoutKeepsText(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "marker")
	t.Setenv("ACPX_TEST_MARKER", marker)
	bin := fakeCLI(t, `printf '{"role":"assistant","content":"超时前的部分正文"}'
touch "$ACPX_TEST_MARKER"
sleep 30
`)
	k := NewKimi()
	k.Bin = bin

	res, err := k.Run(context.Background(), RunRequest{
		Prompt: "x", Timeout: 2 * time.Second, Env: []string{"ACPX_TEST_MARKER"},
	})
	if !errors.Is(err, pkgprocx.ErrTimeout) {
		t.Fatalf("超时应如实上抛: %v", err)
	}
	if _, statErr := os.Stat(marker); statErr != nil {
		t.Fatalf("子进程未在超时前写出（预算过紧，不是文本丢失）: %v", statErr)
	}
	if res == nil || !res.Interrupted {
		t.Fatalf("中断形态应为 RunResult{Interrupted:true}: %+v", res)
	}
	if res.Text != "超时前的部分正文" {
		t.Fatalf("已产出的文本被丢弃: %q", res.Text)
	}
}

// waitForMarker 等假 CLI 的标记文件出现（子进程确实写出了正文）。
func waitForMarker(t *testing.T, path string, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(path); err == nil {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("假 CLI 未在 %v 内写出标记文件", timeout)
}
