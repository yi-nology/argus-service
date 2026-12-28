package execpolicy

import (
	"strings"
	"sync"
	"testing"

	"github.com/oagentkit/tools/cmdpolicy"
	"github.com/oekit/logx"
	"mvdan.cc/sh/v3/syntax"
)

// warnCapture 记录 Warn 事件（消息 + 结构化参数）。
type warnCapture struct {
	logx.Logger
	mu     sync.Mutex
	events [][]any
}

func newWarnCapture() *warnCapture { return &warnCapture{Logger: logx.Nop()} }

func (l *warnCapture) Warn(msg string, keysAndValues ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	event := append([]any{msg}, keysAndValues...)
	l.events = append(l.events, event)
}

func (l *warnCapture) snapshot() [][]any {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([][]any, len(l.events))
	copy(out, l.events)
	return out
}

// 同一危险键只告警一次；新键才产生新日志，且日志只列本次新剥离的键。
func TestSanitizeEnvLogsOncePerKey(t *testing.T) {
	resetEnvStripLog()
	t.Cleanup(resetEnvStripLog)

	log := newWarnCapture()
	Configure(ModeWarn, log)

	SanitizeEnv([]string{"LD_PRELOAD=/tmp/x", "GIT_SSH_COMMAND=/tmp/y", "KEEP=1"})
	events := log.snapshot()
	if len(events) != 1 {
		t.Fatalf("首次剥离日志条数 = %d，期望 1", len(events))
	}
	if events[0][0] != "argus.execpolicy.env_stripped" {
		t.Fatalf("日志事件名 = %v", events[0][0])
	}
	if len(events[0]) != 3 || events[0][1] != "vars" || events[0][2] != "LD_PRELOAD,GIT_SSH_COMMAND" {
		t.Fatalf("首次日志参数 = %v", events[0])
	}

	// 同键再次剥离：不重复告警。
	SanitizeEnv([]string{"LD_PRELOAD=/tmp/x", "GIT_SSH_COMMAND=/tmp/y"})
	if got := len(log.snapshot()); got != 1 {
		t.Fatalf("重复剥离后日志条数 = %d，期望仍为 1", got)
	}

	// 新键：一条新日志，且只列新键。
	SanitizeEnv([]string{"PS4=$(x)", "LD_PRELOAD=/tmp/x"})
	events = log.snapshot()
	if len(events) != 2 {
		t.Fatalf("新键剥离后日志条数 = %d，期望 2", len(events))
	}
	if len(events[1]) != 3 || events[1][2] != "PS4" {
		t.Fatalf("新键日志参数 = %v", events[1])
	}
}

// 未配置时 loadSettings 回落到 warn 缺省；归一化对空 argv 原样返回。
func TestDefaultsForUnconfiguredState(t *testing.T) {
	old := current.Swap(nil)
	t.Cleanup(func() { current.Store(old) })

	if got := loadSettings(); got.mode != ModeWarn {
		t.Fatalf("未配置模式 = %q，期望 warn", got.mode)
	}
	if got := normalizeArgv(nil); got != nil {
		t.Fatalf("normalizeArgv(nil) = %#v，期望 nil", got)
	}
	if got := normalizeArgv([]string{}); len(got) != 0 {
		t.Fatalf("normalizeArgv(空) = %#v，期望空", got)
	}
}

// staticWordValue 按 POSIX 引号语义静态重建命令名（#360）：未引号段消去反斜杠、
// 单引号内原样、双引号内只消去 \$ \` \" \\；含动态 part 判不了。同时钉住
// innerBasenameVerdict 的解析失败/allow 出口。
func TestStaticWordValue(t *testing.T) {
	parser := syntax.NewParser()
	cases := []struct {
		src  string
		want string
		ok   bool
	}{
		{"rm", "rm", true},
		{`r\m`, "rm", true},
		{`'r'\m`, "rm", true},
		{`"r"\m`, "rm", true},
		{`'ch'\mod`, "chmod", true},
		{`"c"h\mod`, "chmod", true},
		{`'r\m'`, `r\m`, true},
		{`"a\rb"`, `a\rb`, true},
		{`"a\"b"`, `a"b`, true},
		{"\"a\\\\b\"", `a\b`, true},
		{"\"a\\$b\"", "a$b", true},
		{"$'r'", "", false},
		{"$X", "", false},
		{`'r'$X`, "", false},
		{`"r$X"`, "", false},
		{"$(echo r)m", "", false},
	}
	if got, ok := staticWordValue(nil); got != "" || ok {
		t.Errorf("staticWordValue(nil) = (%q, %v)，期望 (\"\", false)", got, ok)
	}
	// 脚本 AST 解析失败：innerBasenameVerdict 返回错误（CheckArgv 侧按
	// fail-closed 处置）。
	if _, err := innerBasenameVerdict("git status 'unclosed"); err == nil {
		t.Errorf("innerBasenameVerdict(未闭合引号) = nil error，期望解析失败")
	}
	if v, err := innerBasenameVerdict("git status"); err != nil || v.Decision != cmdpolicy.DecisionAllow {
		t.Errorf("innerBasenameVerdict(git status) = (%v, %v)，期望 allow", v, err)
	}
	for _, c := range cases {
		f, err := parser.Parse(strings.NewReader(c.src+" arg"), "shell -c")
		if err != nil {
			t.Fatalf("Parse(%q): %v", c.src, err)
		}
		call, ok := f.Stmts[0].Cmd.(*syntax.CallExpr)
		if !ok || len(call.Args) == 0 {
			t.Fatalf("Parse(%q) 未产出命令调用", c.src)
		}
		got, gotOK := staticWordValue(call.Args[0])
		if got != c.want || gotOK != c.ok {
			t.Errorf("staticWordValue(%q) = (%q, %v)，期望 (%q, %v)", c.src, got, gotOK, c.want, c.ok)
		}
	}
}
